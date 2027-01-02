package bot

// 回帖抓取补推：活动帖（黑五/GreenCloud 类）持续数天，优惠配置常出现在
// 楼主回帖里。已推送帖在补推窗口内每轮检查新回复（详情最后一页），
// 楼主新回复含配置/价格/优惠码关键词且未补推过时补推一条「活动更新」。
// 普通闲聊回复不推

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

// checkReplies 检查已推送帖的新回复并补推，返回补推条数。
// detail 为本轮已抓的第一页详情；有分页时再抓最后一页（新回复在末页）。
func checkReplies(ctx context.Context, cfg *Config, state *State, em *ExitManager,
	post Post, detail *Detail, opts ScanOptions, now time.Time) (int, error) {
	record, ok := state.PushedRecordOf(post.ID)
	if !ok {
		return 0, nil
	}
	author := record.Author
	if author == "" {
		author = detail.Author
	}
	if author == "" {
		author = post.Author
	}

	replies := detail.Replies
	if detail.MaxPage > 1 {
		// 抓最后一页；基线不在末页时再抓倒数第二页（活动帖一轮可刷多页）
		for page := detail.MaxPage; page >= detail.MaxPage-1 && page > 1; page-- {
			pageURL := strings.TrimSuffix(post.URL, "/") + "/p" + strconv.Itoa(page)
			fetched, err := em.Fetch(ctx, pageURL)
			if err != nil {
				return 0, err
			}
			if fetched.Status != 200 {
				break
			}
			parsed, err := ParseDetailAt(fetched.Body, pageURL, now)
			if err != nil || len(parsed.Replies) == 0 {
				break
			}
			if page == detail.MaxPage {
				replies = parsed.Replies
			} else {
				replies = append(parsed.Replies, replies...)
			}
			// 基线已在本页或更早：不用再往前抓
			if record.LastComment == "" ||
				!commentIDGreater(parsed.Replies[0].ID, record.LastComment) {
				break
			}
		}
	}
	if len(replies) == 0 {
		return 0, nil
	}

	maxID := record.LastComment
	for _, r := range replies {
		if commentIDGreater(r.ID, maxID) {
			maxID = r.ID
		}
	}

	// 旧记录无基线：只建基线不补推，避免开启后把历史回复批量补推；
	// 基线之后（ID 更大）或推送时间之后的新回复才处理。
	baseline := record.LastComment
	pushedAt, _ := time.Parse(time.RFC3339, record.PushedAt)

	pushed := 0
	for _, reply := range replies {
		if baseline != "" && !commentIDGreater(reply.ID, baseline) {
			continue
		}
		if baseline == "" {
			continue // 首次只建基线
		}
		if author != "" && !strings.EqualFold(reply.Author, author) {
			continue // 只认楼主回帖，闲聊不推
		}
		if !reply.PostedAt.IsZero() && IsStale(reply.PostedAt, cfg.ReplyWindowDays(), now) {
			continue
		}
		if !pushedAt.IsZero() && !reply.PostedAt.IsZero() && reply.PostedAt.Before(pushedAt) {
			continue
		}
		if !hasOfferKeywords(reply.Text) {
			continue
		}
		hash := ContentHash(post.ID, reply.ID, reply.Text)
		if state.IsReplyPushed(hash) {
			continue
		}
		// 走同一提取链：把回复当正文构造 Detail，FromReply 标记提取范围
		// 只限回复本身，标题/首楼的旧配置旧价格不参与提取、不凑数
		replyDetail := &Detail{
			Text: reply.Text, Links: reply.Links,
			OrderLinks: reply.OrderLinks, Author: reply.Author,
			PostedAt: reply.PostedAt, FromReply: true,
		}
		info := ExtractOffer(ctx, cfg, em, post, replyDetail)
		if cfg.SkipNonOffer && info.Source == "ai" && !info.IsOffer {
			continue
		}
		if !hasExtractedOffer(info) {
			continue // 回复里提取不到新配置/价格/优惠码：不推，不拿旧内容凑
		}
		// 帖子链接用回复直达链接：套餐在回复里，点开直接看到该楼层，
		// 首楼链接看不到后面页的回复套餐。
		replyPost := post
		if reply.URL != "" {
			replyPost.URL = reply.URL
		}
		message := "🔔 活动更新\n" + FormatMessage(replyPost, info)
		if opts.DryRun {
			fmt.Printf("\n===== [dry-run] 回帖补推 %s 回复 %s =====\n%s\n", post.ID, reply.ID, message)
			pushed++
			continue
		}
		if err := SendTelegram(ctx, cfg, em, message); err != nil {
			return pushed, err
		}
		pushToSubscribers(ctx, cfg, em, state, message)
		state.MarkReplyPushed(hash, post.ID, "活动更新："+post.Title, replyPost.URL,
			info.Merchant+" "+info.Price)
		// 回帖更新同步记入优惠 API feed：同 source_id 更新，发布时间保留首帖的
		publishedAt := detail.PostedAt
		if publishedAt.IsZero() {
			publishedAt = post.PostedAt
		}
		recordNodeAtlasOffers(cfg, state,
			buildNodeAtlasPayloads(replyPost, info, replyDetail, publishedAt))
		pushed++
		log.Printf("已补推回帖 %s 回复 %s: %s", post.ID, reply.ID, post.Title)
	}
	if !opts.DryRun {
		state.UpdateReplyBaseline(post.ID, maxID, author)
	}
	return pushed, nil
}

// hasExtractedOffer 判断提取结果是否含可推送的优惠字段
// （价格/优惠码/任一配置字段）。回帖补推用：回复提取不到新内容就不推。
func hasExtractedOffer(info *OfferInfo) bool {
	if info == nil {
		return false
	}
	for _, v := range []string{info.Price, info.Coupon, info.Plan,
		info.CPU, info.RAM, info.Disk, info.Network} {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	for _, plan := range info.Plans {
		if hasExtractedOffer(plan) {
			return true
		}
	}
	return false
}

func commentIDGreater(a, b string) bool {
	ai, err1 := strconv.ParseInt(a, 10, 64)
	bi, err2 := strconv.ParseInt(b, 10, 64)
	if err1 == nil && err2 == nil {
		return ai > bi
	}
	return a > b
}
