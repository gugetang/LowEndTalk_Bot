package bot

// RSS feed 数据源：分类 feed（分类页 URL + /feed.rss）带发帖时间与作者，
// 与 HTML 列表合并去重后作为候选帖。作者：Alilang

import (
	"bytes"
	"encoding/xml"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// FeedURL 返回分类页对应的 RSS feed 地址（分类页 URL + /feed.rss）。
func FeedURL(categoryURL string) string {
	u := strings.TrimSpace(categoryURL)
	if strings.HasSuffix(u, "/feed.rss") {
		return u
	}
	return strings.TrimSuffix(u, "/") + "/feed.rss"
}

type rssFeed struct {
	Channel struct {
		Title string    `xml:"title"`
		Items []rssItem `xml:"item"`
	} `xml:"channel"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	PubDate     string `xml:"pubDate"`
	Creator     string `xml:"creator"` // dc:creator，按本地名匹配
	Category    string `xml:"category"`
	GUID        string `xml:"guid"`
	Description string `xml:"description"`
}

var guidIDRe = regexp.MustCompile(`^(\d+)@`)

// ParseFeed 解析 RSS feed，产出带发帖时间（pubDate）的帖子列表。
// ID 优先从 link 的 /discussion/<id> 取，其次 guid（"225698@/discussions"）。
func ParseFeed(body []byte, baseURL string) ([]Post, error) {
	var feed rssFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, err
	}
	base, _ := url.Parse(baseURL)
	var posts []Post
	seen := map[string]bool{}
	for _, item := range feed.Channel.Items {
		link := resolveURL(base, strings.TrimSpace(item.Link))
		id := ""
		if m := discussionRe.FindStringSubmatch(link); m != nil {
			id = m[1]
		} else if m := guidIDRe.FindStringSubmatch(strings.TrimSpace(item.GUID)); m != nil {
			id = m[1]
		}
		title := strings.TrimSpace(item.Title)
		if id == "" || title == "" || seen[id] {
			continue
		}
		seen[id] = true
		posts = append(posts, Post{
			ID:       id,
			Title:    title,
			URL:      link,
			Author:   strings.TrimSpace(item.Creator),
			PostedAt: parseTimeAttr(item.PubDate),
			Category: strings.TrimSpace(item.Category),
			Summary:  htmlToText(item.Description),
		})
	}
	return posts, nil
}

// htmlToText 把 feed description 的 HTML 摘要转纯文本。
func htmlToText(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	doc, err := html.Parse(bytes.NewReader([]byte(s)))
	if err != nil {
		return strings.Join(strings.Fields(s), " ")
	}
	base, _ := url.Parse("https://lowendtalk.com/")
	return cleanText(renderText(doc, base))
}

// MergePosts 合并 feed 与 HTML 列表结果并按 ID 去重：
// 同 ID 以 feed 的发帖时间/作者/标题为准，浏览/回复/最后回复/置顶等取 HTML 的；
// 顺序保持 HTML 列表顺序，feed 独有帖追加在后。任一为空时返回另一方。
func MergePosts(feedPosts, htmlPosts []Post) []Post {
	if len(feedPosts) == 0 {
		return htmlPosts
	}
	if len(htmlPosts) == 0 {
		return feedPosts
	}
	byID := make(map[string]Post, len(feedPosts))
	for _, p := range feedPosts {
		byID[p.ID] = p
	}
	merged := make([]Post, 0, len(htmlPosts)+len(feedPosts))
	seen := map[string]bool{}
	for _, hp := range htmlPosts {
		seen[hp.ID] = true
		if fp, ok := byID[hp.ID]; ok {
			merged = append(merged, mergePost(fp, hp))
		} else {
			merged = append(merged, hp)
		}
	}
	for _, fp := range feedPosts {
		if !seen[fp.ID] {
			merged = append(merged, fp)
		}
	}
	return merged
}

func mergePost(feed, list Post) Post {
	out := list
	if !feed.PostedAt.IsZero() {
		out.PostedAt = feed.PostedAt
	}
	if feed.Author != "" {
		out.Author = feed.Author
	}
	if feed.Title != "" {
		out.Title = feed.Title
	}
	if out.URL == "" {
		out.URL = feed.URL
	}
	if out.Summary == "" {
		out.Summary = feed.Summary
	}
	if out.Category == "" {
		out.Category = feed.Category
	}
	return out
}
