package bot

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseListPagePinnedCountsPagination(t *testing.T) {
	body, err := os.ReadFile("testdata/offers_pinned.html")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	page, err := ParseListPageAt(body, "https://lowendtalk.com/categories/offers", now)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Posts) != 3 {
		t.Fatalf("应解析 3 帖，得到 %d", len(page.Posts))
	}
	pinned := page.Posts[0]
	if !pinned.Pinned || pinned.Closed {
		t.Errorf("置顶标记错误: %+v", pinned)
	}
	if pinned.Views != 48359 || pinned.Comments != 1234 {
		t.Errorf("title 精确计数错误: views=%d comments=%d", pinned.Views, pinned.Comments)
	}
	if pinned.Author != "Admin" || pinned.LastReplyAt.Format(time.RFC3339) != "2026-12-30T07:00:00Z" {
		t.Errorf("置顶帖作者/最后回复错误: %+v", pinned)
	}
	closed := page.Posts[1]
	if !closed.Closed || closed.Pinned {
		t.Errorf("关闭标记错误: %+v", closed)
	}
	if closed.Views != 48400 || closed.Comments != 2500 {
		t.Errorf("48.4K 形式计数错误: views=%d comments=%d", closed.Views, closed.Comments)
	}
	if !closed.LastReplyAt.Equal(now.Add(-3 * time.Hour)) {
		t.Errorf("相对时间解析错误: %v", closed.LastReplyAt)
	}
	// title 属性优先于相对时间文本
	third := page.Posts[2]
	if third.LastReplyAt.Format(time.RFC3339) != "2026-12-29T20:00:00Z" {
		t.Errorf("title 时间兜底错误: %v", third.LastReplyAt)
	}
	if page.NextURL != "https://lowendtalk.com/categories/offers/p2" || page.MaxPage != 169 || page.Page != 1 {
		t.Errorf("分页信息错误: next=%s max=%d page=%d", page.NextURL, page.MaxPage, page.Page)
	}
	// 第二页的下一页应为 p3
	page2, err := ParseListPageAt(body, "https://lowendtalk.com/categories/offers/p2", now)
	if err != nil {
		t.Fatal(err)
	}
	if page2.Page != 2 || page2.NextURL != "https://lowendtalk.com/categories/offers/p3" {
		t.Errorf("第二页分页错误: page=%d next=%s", page2.Page, page2.NextURL)
	}
}

func TestParseTimeFormats(t *testing.T) {
	cases := map[string]string{
		"Wed, 30 Dec 2026 06:00:00 +0000": "2026-12-30T06:00:00Z", // RFC1123Z (feed)
		"Wed, 30 Dec 2026 06:00:00 GMT":   "2026-12-30T06:00:00Z", // RFC1123
		"December 30, 2026 7:00AM":        "2026-12-30T07:00:00Z", // LET title
		"December 30, 2026 7:00 PM":       "2026-12-30T19:00:00Z",
		"2026-12-30T07:00:00+00:00":       "2026-12-30T07:00:00Z",
		"Edited December 30, 2026 9:30AM": "", // parseEditedTitle 处理，不在此列
	}
	for input, want := range cases {
		if want == "" {
			continue
		}
		if got := parseTimeAttr(input).Format(time.RFC3339); got != want {
			t.Errorf("parseTimeAttr(%q)=%s want %s", input, got, want)
		}
	}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	rel := map[string]time.Duration{
		"just now":      0,
		"5 minutes ago": -5 * time.Minute,
		"an hour ago":   -time.Hour,
		"2 days ago":    -48 * time.Hour,
		"yesterday":     -24 * time.Hour,
	}
	for input, delta := range rel {
		if got := parseRelativeTime(input, now); !got.Equal(now.Add(delta)) {
			t.Errorf("parseRelativeTime(%q)=%v want %v", input, got, now.Add(delta))
		}
	}
	if got := parseEditedTitle("Edited December 30, 2026 9:30AM by RichHost"); got.Format(time.RFC3339) != "2026-12-30T09:30:00Z" {
		t.Errorf("编辑时间解析错误: %v", got)
	}
	if parseCountText("48.4K") != 48400 || parseCountText("1.2M") != 1200000 || parseCountText("592 views") != 592 {
		t.Error("parseCountText 错误")
	}
}

func TestParseDetailRich(t *testing.T) {
	body, err := os.ReadFile("testdata/detail_rich.html")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := ParseDetail(body, "https://lowendtalk.com/discussion/900200/rich")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Author != "RichHost" {
		t.Errorf("作者错误: %s", detail.Author)
	}
	if detail.PostedAt.Format(time.RFC3339) != "2026-12-30T06:00:00Z" {
		t.Errorf("发帖时间错误: %v", detail.PostedAt)
	}
	if detail.EditedAt.Format(time.RFC3339) != "2026-12-30T09:30:00Z" {
		t.Errorf("编辑时间应取首帖而非评论: %v", detail.EditedAt)
	}
	for _, want := range []string{
		"KVM-1 | 1GB | $10/year",
		"Plan | RAM | Price",
		"[图片: Winter Sale Banner]",
		"[图片]",
		"Order Now (https://richhost.test/cart.php?a=add&pid=7)",
	} {
		if !strings.Contains(detail.Text, want) {
			t.Errorf("正文缺少 %q:\n%s", want, detail.Text)
		}
	}
	for _, unwanted := range []string{"quoted old price", "signature", "script text", "comment text"} {
		if strings.Contains(detail.Text, unwanted) {
			t.Errorf("正文不应包含 %q:\n%s", unwanted, detail.Text)
		}
	}
	// 结构化链接带文字，旧 Links 兼容
	foundText := false
	for _, link := range detail.LinkDetails {
		if link.URL == "https://richhost.test/cart.php?a=add&pid=7" && link.Text == "Order Now" {
			foundText = true
		}
	}
	if !foundText || len(detail.Links) != len(detail.LinkDetails) {
		t.Errorf("结构化链接错误: %+v links=%v", detail.LinkDetails, detail.Links)
	}
	// OrderLinks：cart/pid 与 checkout 在前，排除 LET/图片/社交
	if len(detail.OrderLinks) != 3 {
		t.Fatalf("OrderLinks 应剩 3 条（cart/checkout/主页）: %+v", detail.OrderLinks)
	}
	if !strings.Contains(detail.OrderLinks[0].URL, "pid=7") && !strings.Contains(detail.OrderLinks[0].URL, "checkout") {
		t.Errorf("OrderLinks 首选应为订购链接: %+v", detail.OrderLinks)
	}
	for _, link := range detail.OrderLinks {
		if strings.Contains(link.URL, "lowendtalk.com") || strings.Contains(link.URL, "twitter.com") ||
			strings.HasSuffix(link.URL, ".jpg") {
			t.Errorf("OrderLinks 不应含排除项: %s", link.URL)
		}
	}
	if detail.OrderLinks[2].URL != "https://richhost.test/" {
		t.Errorf("商家主页应排最后: %+v", detail.OrderLinks)
	}
}

func TestRankOrderLinksMerchantDomain(t *testing.T) {
	links := []Link{
		{URL: "https://other.test/page", Text: "partner"},
		{URL: "https://examplehost.test/", Text: "home"},
		{URL: "https://examplehost.test/cart.php?pid=1", Text: "order"},
	}
	ranked := RankOrderLinks(links, "ExampleHost")
	if len(ranked) != 3 || !strings.Contains(ranked[0].URL, "pid=1") || ranked[1].URL != "https://examplehost.test/" {
		t.Errorf("商家域名排序错误: %+v", ranked)
	}
}
