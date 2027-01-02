package bot

// engine：定时扫描 LowEndTalk 分类新帖（RSS feed + HTML 列表合并、多分类翻页），
// 并发抓详情、AI 提取后推送 Telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"strings"
	"sync"
	"time"
)

// ScanResult 是一轮扫描的统计。
type ScanResult struct {
	Found           int
	Recent          int
	Pushed          int
	Repushed        int
	ReplyPushed     int
	NodeAtlasPushed int // 本轮记入优惠 API feed 条数
	SkippedOld      int
	SkippedNonOffer int
	SkippedRetry    int // 退避未到期跳过
	Failed          int
	Blocked         bool
	ExitUsed        string
}

func (r *ScanResult) String() string {
	return fmt.Sprintf("列表 %d 帖，窗口内 %d，推送 %d，重推 %d，回帖补推 %d，优惠API %d，过期跳过 %d，非优惠跳过 %d，退避跳过 %d，失败 %d，被拦截=%v，出口=%s",
		r.Found, r.Recent, r.Pushed, r.Repushed, r.ReplyPushed, r.NodeAtlasPushed, r.SkippedOld, r.SkippedNonOffer,
		r.SkippedRetry, r.Failed, r.Blocked, r.ExitUsed)
}

// ScanOptions 控制单轮扫描行为。
type ScanOptions struct {
	DryRun bool // 只打印消息不推送、不记去重
	Now    time.Time
}

// ScanOnce 执行一轮扫描：多分类抓取（feed/html 按 FEED_MODE）-> 合并去重 ->
// 时间窗口过滤 -> 并发抓详情 -> AI 提取 -> TG 推送。
func ScanOnce(ctx context.Context, cfg *Config, state *State, em *ExitManager, opts ScanOptions) (*ScanResult, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	result := &ScanResult{}
	state.Reload() // 读最新健康标记

	posts, exitUsed, blocked, err := collectPosts(ctx, cfg, em, now)
	result.ExitUsed = exitUsed
	if blocked {
		result.Blocked = true
		state.SetEngine(func(s *EngineStatus) {
			s.Status = "blocked"
			s.LastScanAt = nowISO()
			s.LastResult = result.String()
			if err != nil {
				s.LastError = err.Error()
			}
		})
		return result, nil
	}
	if err != nil {
		return result, err
	}
	result.Found = len(posts)
	recent := FilterRecent(posts, cfg.PostLookbackDays, now)
	result.Recent = len(recent)
	if cfg.ReplyWatch {
		// 回帖补推候选：已推送、最后回复在补推窗口内的帖（首帖可早于 lookback）
		inRecent := map[string]bool{}
		for _, post := range recent {
			inRecent[post.ID] = true
		}
		for _, post := range posts {
			if inRecent[post.ID] || !state.IsPushed(post.ID) {
				continue
			}
			last := post.LastReplyAt
			if last.IsZero() {
				last = post.PostedAt
			}
			if !IsStale(last, cfg.ReplyWindowDays(), now) {
				recent = append(recent, post)
			}
		}
	}

	// 预筛选：去重 / 重推候选 / 失败上限 / 退避 / 强判定非优惠
	var jobs []Post
	for _, post := range recent {
		if state.IsPushed(post.ID) && !cfg.RepushOnEdit && !cfg.ReplyWatch {
			continue
		}
		if !state.IsPushed(post.ID) && state.IsProcessed(post.ID) {
			continue // 已跳过（seen）
		}
		if cfg.SkipNonOffer && !state.IsPushed(post.ID) && IsStrongNonOfferTitle(post.Title) {
			result.SkippedNonOffer++
			if !opts.DryRun {
				state.MarkSeen(post.ID, "非优惠帖")
			}
			continue
		}
		if state.FailureCount(post.ID) >= cfg.MaxPostFailures && cfg.MaxPostFailures > 0 {
			if !opts.DryRun {
				state.MarkSeen(post.ID, "失败次数达上限")
			}
			continue
		}
		if !state.RetryDue(post.ID, now) {
			result.SkippedRetry++
			continue
		}
		jobs = append(jobs, post)
	}

	runJobs(ctx, cfg, state, em, jobs, opts, now, result)

	state.SetEngine(func(s *EngineStatus) {
		if result.Blocked {
			s.Status = "blocked"
		} else {
			s.Status = "running"
			s.LastError = ""
		}
		s.LastScanAt = nowISO()
		s.LastResult = result.String()
	})
	return result, nil
}

// collectPosts 按 FEED_MODE 抓取全部配置分类并合并去重。
// 返回帖子、所用出口、是否全部出口被拦截、错误。
// 单分类失败不影响其它分类；全部失败才算被拦截/出错。
func collectPosts(ctx context.Context, cfg *Config, em *ExitManager, now time.Time) ([]Post, string, bool, error) {
	mode := cfg.FeedModeNormalized()
	var all []Post
	seen := map[string]bool{}
	exitUsed := ""
	var errs []error
	blockedErrs := 0
	categories := cfg.Categories()

	for _, category := range categories {
		var feedPosts, htmlPosts []Post
		var feedErr, htmlErr error
		var feedExit, htmlExit string

		if mode == "auto" || mode == "feed" {
			feedPosts, feedExit, feedErr = fetchFeed(ctx, em, category)
			if feedErr != nil {
				log.Printf("分类 %s feed 抓取失败: %v", category, feedErr)
			}
		}
		if mode == "auto" || mode == "html" {
			// auto 且 feed 成功时仍抓 HTML 补浏览/回复/最后回复并合并；
			// feed 失败时 HTML 是回退数据源。
			htmlPosts, htmlExit, htmlErr = fetchListPages(ctx, cfg, em, category, now)
			if htmlErr != nil {
				log.Printf("分类 %s 列表抓取失败: %v", category, htmlErr)
			}
		}

		posts := MergePosts(feedPosts, htmlPosts)
		if len(posts) == 0 {
			for _, e := range []error{feedErr, htmlErr} {
				if e == nil {
					continue
				}
				errs = append(errs, e)
				var allErr *AllExitsError
				if errors.As(e, &allErr) {
					blockedErrs++
				}
			}
			continue
		}
		if exitUsed == "" {
			exitUsed = feedExit
			if exitUsed == "" {
				exitUsed = htmlExit
			}
		}
		for _, post := range posts {
			if post.Category == "" {
				post.Category = category
			}
			if !seen[post.ID] {
				seen[post.ID] = true
				all = append(all, post)
			}
		}
	}

	if len(all) == 0 && len(errs) > 0 {
		if blockedErrs == len(errs) {
			return nil, exitUsed, true, errs[0]
		}
		return nil, exitUsed, false, errs[0]
	}
	return all, exitUsed, false, nil
}

// fetchFeed 抓取并解析分类 RSS feed。
func fetchFeed(ctx context.Context, em *ExitManager, category string) ([]Post, string, error) {
	feedURL := FeedURL(category)
	fetched, err := em.Fetch(ctx, feedURL)
	if err != nil {
		return nil, "", err
	}
	if fetched.Status != 200 {
		return nil, fetched.Candidate.Label, fmt.Errorf("feed HTTP %d", fetched.Status)
	}
	posts, err := ParseFeed(fetched.Body, category)
	if err != nil {
		return nil, fetched.Candidate.Label, fmt.Errorf("解析 feed 失败: %w", err)
	}
	if len(posts) == 0 {
		return nil, fetched.Candidate.Label, fmt.Errorf("feed 无帖子")
	}
	return posts, fetched.Candidate.Label, nil
}

// fetchListPages 抓取分类列表并按上限翻页。停止条件：无下一页、达翻页上限，
// 或整页非置顶帖最后回复都超出时间窗口（更后面的页只会更旧）。
func fetchListPages(ctx context.Context, cfg *Config, em *ExitManager, category string, now time.Time) ([]Post, string, error) {
	var all []Post
	seen := map[string]bool{}
	exitUsed := ""
	pageURL := category
	for page := 1; page <= cfg.MaxPages() && pageURL != ""; page++ {
		fetched, err := em.Fetch(ctx, pageURL)
		if err != nil {
			if page == 1 {
				return nil, "", err
			}
			log.Printf("分类 %s 第 %d 页抓取失败，停止翻页: %v", category, page, err)
			break
		}
		if fetched.Status != 200 {
			if page == 1 {
				return nil, fetched.Candidate.Label, fmt.Errorf("列表页 HTTP %d", fetched.Status)
			}
			break
		}
		if exitUsed == "" {
			exitUsed = fetched.Candidate.Label
		}
		parsed, err := ParseListPageAt(fetched.Body, pageURL, now)
		if err != nil {
			if page == 1 {
				return nil, exitUsed, fmt.Errorf("解析列表页失败: %w", err)
			}
			break
		}
		for _, post := range parsed.Posts {
			if !seen[post.ID] {
				seen[post.ID] = true
				all = append(all, post)
			}
		}
		if pageAllStale(parsed.Posts, cfg.PostLookbackDays, now) {
			break
		}
		pageURL = parsed.NextURL
	}
	return all, exitUsed, nil
}

// pageAllStale 判断整页是否都已超出窗口：非置顶帖的最后回复（无则发帖时间）
// 全部过期且至少有一帖有时间。时间全未知的页不判停。
func pageAllStale(posts []Post, days int, now time.Time) bool {
	if days <= 0 || len(posts) == 0 {
		return false
	}
	hasTimed := false
	for _, post := range posts {
		if post.Pinned {
			continue
		}
		t := post.LastReplyAt
		if t.IsZero() {
			t = post.PostedAt
		}
		if t.IsZero() {
			return false
		}
		hasTimed = true
		if !IsStale(t, days, now) {
			return false
		}
	}
	return hasTimed
}

// postOutcome 是单帖处理结果，由汇总协程统一计数（并发安全）。
type postOutcome struct {
	post            Post
	pushed          bool
	repushed        bool
	replyPushed     int
	nodeAtlasPushed bool
	old             bool
	nonOffer        bool
	err             error
}

// runJobs 并发处理帖子：DETAIL_CONCURRENCY 个 worker，详情请求前随机抖动间隔。
func runJobs(ctx context.Context, cfg *Config, state *State, em *ExitManager,
	jobs []Post, opts ScanOptions, now time.Time, result *ScanResult) {
	if len(jobs) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobCh := make(chan Post)
	outCh := make(chan postOutcome, len(jobs))
	var wg sync.WaitGroup
	for i := 0; i < cfg.Concurrency(); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for post := range jobCh {
				if ctx.Err() != nil {
					outCh <- postOutcome{post: post}
					continue
				}
				jitterSleep(ctx, cfg)
				outCh <- processPost(ctx, cfg, state, em, post, opts, now)
			}
		}()
	}
	go func() {
		for _, post := range jobs {
			jobCh <- post
		}
		close(jobCh)
	}()
	go func() {
		wg.Wait()
		close(outCh)
	}()

	for outcome := range outCh {
		switch {
		case outcome.err != nil:
			var allErr *AllExitsError
			if errors.As(outcome.err, &allErr) {
				// 详情页全部出口失败：整轮按被拦截处理，取消剩余任务
				if !result.Blocked {
					result.Blocked = true
					state.SetEngine(func(s *EngineStatus) {
						s.Status = "blocked"
						s.LastError = allErr.Error()
					})
				}
				cancel()
				continue
			}
			if errors.Is(outcome.err, context.Canceled) || ctx.Err() != nil && result.Blocked {
				continue
			}
			result.Failed++
			if !opts.DryRun {
				n := state.RecordFailureAt(outcome.post.ID, now)
				log.Printf("帖子 %s 处理失败（第 %d 次，退避 %s）: %v",
					outcome.post.ID, n, FailureBackoff(n), outcome.err)
			} else {
				log.Printf("帖子 %s 处理失败: %v", outcome.post.ID, outcome.err)
			}
		case outcome.repushed:
			result.Repushed++
			result.Pushed++
			result.ReplyPushed += outcome.replyPushed
			if outcome.nodeAtlasPushed {
				result.NodeAtlasPushed++
			}
		case outcome.pushed:
			result.Pushed++
			result.ReplyPushed += outcome.replyPushed
			if outcome.nodeAtlasPushed {
				result.NodeAtlasPushed++
			}
		case outcome.replyPushed > 0:
			result.ReplyPushed += outcome.replyPushed
		case outcome.old:
			result.SkippedOld++
		case outcome.nonOffer:
			result.SkippedNonOffer++
		}
	}
}

// jitterSleep 在详情请求前随机等待 FETCH_DELAY_MIN_MS ~ MAX_MS。
func jitterSleep(ctx context.Context, cfg *Config) {
	lo, hi := cfg.FetchDelayRange()
	if hi <= 0 {
		return
	}
	delay := lo
	if hi > lo {
		delay += rand.Intn(hi - lo + 1)
	}
	if delay <= 0 {
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Duration(delay) * time.Millisecond):
	}
}

func processPost(ctx context.Context, cfg *Config, state *State, em *ExitManager,
	post Post, opts ScanOptions, now time.Time) postOutcome {
	outcome := postOutcome{post: post}
	fetched, err := em.Fetch(ctx, post.URL)
	if err != nil {
		outcome.err = err
		return outcome
	}
	if fetched.Status != 200 {
		outcome.err = fmt.Errorf("详情页 HTTP %d", fetched.Status)
		return outcome
	}
	detail, err := ParseDetailAt(fetched.Body, post.URL, now)
	if err != nil {
		outcome.err = fmt.Errorf("解析详情页失败: %w", err)
		return outcome
	}
	if post.Author == "" {
		post.Author = detail.Author
	}
	if post.PostedAt.IsZero() {
		post.PostedAt = detail.PostedAt
	}
	alreadyPushed := state.IsPushed(post.ID)

	// 用首帖发布时间校正时间窗口（列表页只有最后回复时间）；
	// 已推送帖开回帖补推时首帖可早于窗口（活动帖持续数天）
	if IsStale(detail.PostedAt, cfg.PostLookbackDays, now) &&
		!(alreadyPushed && cfg.ReplyWatch) {
		outcome.old = true
		if !opts.DryRun && !alreadyPushed {
			state.MarkSeen(post.ID, "超出时间窗口")
		}
		return outcome
	}

	// 正文哈希：正文 + 订购链接（价格相关文本已在正文中）
	var orderURLs []string
	for _, link := range detail.OrderLinks {
		orderURLs = append(orderURLs, link.URL)
	}
	hash := ContentHash(detail.Text, strings.Join(orderURLs, "\n"))

	// 编辑重推判断：已推送帖只有 EditedAt 与哈希都变化才重推；
	// 未重推时检查回帖补推
	if alreadyPushed {
		record, _ := state.PushedRecordOf(post.ID)
		editedChanged := !detail.EditedAt.IsZero() &&
			detail.EditedAt.UTC().Format(time.RFC3339) != record.EditedAt
		repush := cfg.RepushOnEdit && record.ContentHash != "" &&
			editedChanged && hash != record.ContentHash
		if !repush {
			if !opts.DryRun && (record.ContentHash == "" || editedChanged) {
				state.UpdatePushedMeta(post.ID, hash, detail.EditedAt)
			}
			if cfg.ReplyWatch {
				n, err := checkReplies(ctx, cfg, state, em, post, detail, opts, now)
				outcome.replyPushed = n
				if err != nil {
					outcome.err = err
				}
			}
			return outcome
		}
		outcome.repushed = true
	}

	info := ExtractOffer(ctx, cfg, em, post, detail)
	// AI 明确判定非优惠（求助/讨论）时跳过推送
	if cfg.SkipNonOffer && info.Source == "ai" && !info.IsOffer {
		outcome.nonOffer = true
		outcome.repushed = false
		if !opts.DryRun && !alreadyPushed {
			state.MarkSeen(post.ID, "非优惠帖")
		}
		return outcome
	}

	message := FormatMessage(post, info)
	if opts.DryRun {
		fmt.Printf("\n===== [dry-run] 帖子 %s（AI 来源: %s）=====\n%s\n", post.ID, info.Source, message)
		if cfg.NodeAtlasEnabled {
			payloadJSON, _ := json.Marshal(buildNodeAtlasPayloads(post, info, detail, time.Time{}))
			fmt.Printf("[dry-run] 优惠 API payload: %s\n", payloadJSON)
		}
		outcome.pushed = true
		return outcome
	}
	if err := SendTelegram(ctx, cfg, em, message); err != nil {
		outcome.err = err
		outcome.repushed = false
		return outcome
	}
	pushToSubscribers(ctx, cfg, em, state, message)
	summary := info.Summary
	if info.Merchant != "" {
		summary = info.Merchant + " " + info.Price
		if len(info.Plans) >= 2 {
			var prices []string
			for _, plan := range info.Plans {
				if plan.Price != "" {
					prices = append(prices, plan.Price)
				}
			}
			summary = info.Merchant + " " + strings.Join(prices, " / ")
		}
	}
	state.MarkPushedMeta(post.ID, post.Title, post.URL, summary, hash, detail.EditedAt)
	if cfg.ReplyWatch {
		// 建回帖基线：推送时已见的最大回复 ID，之后的新回复才补推。
		// 多页帖第一页的回复 ID 不是最新，拿它当基线会把末页旧回复
		// 当新回复补推；多页时不设基线，下一轮 checkReplies 抓末页建基线。
		maxID := ""
		if detail.MaxPage <= 1 {
			for _, r := range detail.Replies {
				if commentIDGreater(r.ID, maxID) {
					maxID = r.ID
				}
			}
		}
		author := post.Author
		if author == "" {
			author = detail.Author
		}
		state.UpdateReplyBaseline(post.ID, maxID, author)
	}
	// 同步记入优惠 API feed（接收方主动拉取，不影响 Telegram 结果）
	outcome.nodeAtlasPushed = recordNodeAtlasOffers(cfg, state,
		buildNodeAtlasPayloads(post, info, detail, time.Time{}))
	outcome.pushed = true
	if outcome.repushed {
		log.Printf("已重推编辑帖子 %s: %s", post.ID, post.Title)
	} else {
		log.Printf("已推送帖子 %s: %s", post.ID, post.Title)
	}
	return outcome
}

// RunEngine 是 engine 主循环：随机间隔扫描，全部出口被拦截时休眠，
// 并按配置间隔自动检测出口健康。每轮重新加载配置，后台修改即时生效。
func RunEngine(ctx context.Context) error {
	state := LoadState()
	log.Printf("LowEndTalk_Bot engine 启动，数据目录 %s", DataDir())
	var lastHealthCheck time.Time
	for {
		cfg := LoadConfig()
		em := &ExitManager{Cfg: cfg, State: state}

		result, err := ScanOnce(ctx, cfg, state, em, ScanOptions{})
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			log.Printf("扫描出错: %v", err)
			state.SetEngine(func(s *EngineStatus) { s.LastError = err.Error() })
		} else {
			log.Printf("扫描完成: %s", result)
		}

		// 自动健康检测
		if cfg.ProxyOn() && cfg.ExitHealthInterval > 0 && len(cfg.Exits) > 0 &&
			time.Since(lastHealthCheck) >= time.Duration(cfg.ExitHealthInterval)*time.Second {
			lastHealthCheck = time.Now()
			results := em.CheckAllHealth(ctx)
			for id, r := range results {
				log.Printf("出口健康检测 %s: ok=%v ip=%s latency=%dms let_ok=%v %s",
					id, r.OK, r.IP, r.LatencyMS, r.LETOK, r.Error)
			}
		}

		sleep := scanSleep(cfg, result)
		next := time.Now().Add(sleep)
		state.SetEngine(func(s *EngineStatus) {
			if result != nil && result.Blocked {
				s.Status = "blocked"
			} else {
				s.Status = "sleeping"
			}
			s.NextScanAt = next.UTC().Format(time.RFC3339)
		})
		log.Printf("休眠 %s，下次扫描 %s", sleep.Round(time.Second), next.Format("15:04:05"))
		select {
		case <-ctx.Done():
			log.Printf("engine 退出")
			return nil
		case <-time.After(sleep):
		}
	}
}

func scanSleep(cfg *Config, result *ScanResult) time.Duration {
	if result != nil && result.Blocked {
		if cfg.BlockedSleepSeconds > 0 {
			return time.Duration(cfg.BlockedSleepSeconds) * time.Second
		}
		return 30 * time.Minute
	}
	lo, hi := cfg.ScanIntervalMin, cfg.ScanIntervalMax
	if lo < 1 {
		lo = 90
	}
	if hi < lo {
		hi = lo
	}
	return time.Duration(lo+rand.Intn(hi-lo+1)) * time.Second
}
