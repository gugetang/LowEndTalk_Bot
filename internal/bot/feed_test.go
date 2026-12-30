package bot

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseFeed(t *testing.T) {
	body, err := os.ReadFile("testdata/feed.xml")
	if err != nil {
		t.Fatal(err)
	}
	posts, err := ParseFeed(body, "https://lowendtalk.com/categories/offers")
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 3 {
		t.Fatalf("feed 应解析 3 条，得到 %d", len(posts))
	}
	first := posts[0]
	if first.ID != "900001" || first.Author != "ExampleHost" {
		t.Errorf("feed 首条 ID/作者错误: %+v", first)
	}
	if first.PostedAt.Format(time.RFC3339) != "2026-12-30T06:00:00Z" {
		t.Errorf("feed 发帖时间错误: %v", first.PostedAt)
	}
	if !strings.Contains(first.Summary, "2GB KVM") || strings.Contains(first.Summary, "<p>") {
		t.Errorf("feed 摘要应为纯文本: %q", first.Summary)
	}
	if posts[2].ID != "900003" {
		t.Errorf("guid 兜底 ID 错误: %+v", posts[2])
	}
	if FeedURL("https://lowendtalk.com/categories/offers") != "https://lowendtalk.com/categories/offers/feed.rss" ||
		FeedURL("https://lowendtalk.com/categories/offers/") != "https://lowendtalk.com/categories/offers/feed.rss" ||
		FeedURL("https://lowendtalk.com/categories/offers/feed.rss") != "https://lowendtalk.com/categories/offers/feed.rss" {
		t.Error("FeedURL 规律错误")
	}
}

func TestMergePostsFeedWinsTime(t *testing.T) {
	feedTime := time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC)
	replyTime := time.Date(2026, 12, 30, 7, 0, 0, 0, time.UTC)
	feed := []Post{
		{ID: "1", Title: "Feed Title", Author: "FeedAuthor", PostedAt: feedTime, URL: "https://lowendtalk.com/discussion/1/x"},
		{ID: "3", Title: "Feed Only", PostedAt: feedTime},
	}
	list := []Post{
		{ID: "1", Title: "List Title", Author: "ListAuthor", LastReplyAt: replyTime, Views: 100, Comments: 5, Pinned: true},
		{ID: "2", Title: "List Only", LastReplyAt: replyTime},
	}
	merged := MergePosts(feed, list)
	if len(merged) != 3 {
		t.Fatalf("合并去重应为 3 帖: %+v", merged)
	}
	first := merged[0]
	if !first.PostedAt.Equal(feedTime) || first.Author != "FeedAuthor" || first.Title != "Feed Title" {
		t.Errorf("同 ID 应以 feed 时间/作者/标题为准: %+v", first)
	}
	if first.Views != 100 || first.Comments != 5 || !first.Pinned || !first.LastReplyAt.Equal(replyTime) {
		t.Errorf("HTML 统计字段应保留: %+v", first)
	}
	if merged[2].ID != "3" {
		t.Errorf("feed 独有帖应追加: %+v", merged)
	}
	if len(MergePosts(nil, list)) != 2 || len(MergePosts(feed, nil)) != 2 {
		t.Error("单方为空时应返回另一方")
	}
}

func TestConfigCategoriesAndClamps(t *testing.T) {
	cfg := defaultConfig()
	if cats := cfg.Categories(); len(cats) != 1 || cats[0] != defaultOffersURL {
		t.Errorf("默认分类错误: %v", cats)
	}
	cfg.LETCategories = "https://lowendtalk.com/categories/offers, https://lowendtalk.com/categories/shared-hosting-offers/"
	if cats := cfg.Categories(); len(cats) != 2 || cats[1] != "https://lowendtalk.com/categories/shared-hosting-offers" {
		t.Errorf("多分类解析错误: %v", cats)
	}
	// LET_OFFERS_URL 改成非默认时与分类合并
	cfg.LETCategories = "https://lowendtalk.com/categories/offers"
	cfg.LETOffersURL = "https://lowendtalk.com/categories/dedicated-server-offers"
	if cats := cfg.Categories(); len(cats) != 2 {
		t.Errorf("自定义 Offers 应合并: %v", cats)
	}
	cfg.LETMaxPages = 99
	if cfg.MaxPages() != 5 {
		t.Error("翻页上限应钳制为 5")
	}
	cfg.LETMaxPages = 0
	if cfg.MaxPages() != 1 {
		t.Error("LET_MAX_PAGES=0 应只抓第一页")
	}
	cfg.DetailConcurrency = 99
	if cfg.Concurrency() != 8 {
		t.Error("并发应钳制为 8")
	}
	cfg.DetailConcurrency = 0
	if cfg.Concurrency() != 1 {
		t.Error("并发下限应为 1")
	}
	cfg.FeedMode = "bogus"
	if cfg.FeedModeNormalized() != "auto" {
		t.Error("非法 FEED_MODE 应按 auto")
	}
	cfg.FetchDelayMinMS, cfg.FetchDelayMaxMS = 2000, 800
	if lo, hi := cfg.FetchDelayRange(); lo != 2000 || hi != 2000 {
		t.Errorf("延迟范围应修正为 lo<=hi: %d %d", lo, hi)
	}
	// 新配置项应出现在后台可编辑字段中
	keys := map[string]bool{}
	for _, field := range defaultConfig().EditableFields() {
		keys[field.Key] = true
	}
	for _, key := range []string{
		"FETCH_DELAY_MIN_MS", "FETCH_DELAY_MAX_MS", "DETAIL_CONCURRENCY",
		"REPUSH_ON_EDIT", "SKIP_NON_OFFER"} {
		if !keys[key] {
			t.Errorf("配置 %s 未出现在后台字段", key)
		}
	}
	// 以下 4 项不在后台显示（仅 env/config.json 可配）
	for _, key := range []string{"LET_OFFERS_URL", "LET_CATEGORIES", "FEED_MODE", "LET_MAX_PAGES"} {
		if keys[key] {
			t.Errorf("配置 %s 不应出现在后台字段", key)
		}
	}
}
