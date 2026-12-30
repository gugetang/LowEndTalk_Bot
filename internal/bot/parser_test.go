package bot

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseList(t *testing.T) {
	body, err := os.ReadFile("testdata/offers_list.html")
	if err != nil {
		t.Fatal(err)
	}
	posts, err := ParseList(body, "https://lowendtalk.com/categories/offers")
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 3 {
		t.Fatalf("应解析 3 帖，得到 %d", len(posts))
	}
	first := posts[0]
	if first.ID != "900001" || !strings.Contains(first.Title, "ExampleHost") {
		t.Errorf("首帖解析错误: %+v", first)
	}
	if first.URL != "https://lowendtalk.com/discussion/900001/example-host-2gb-kvm-12-year-in-frankfurt" {
		t.Errorf("首帖链接错误: %s", first.URL)
	}
	if first.Author != "ExampleHost" {
		t.Errorf("作者解析错误: %s", first.Author)
	}
	// 列表页没有发帖时间，只有最后回复时间
	if !first.PostedAt.IsZero() {
		t.Errorf("列表页 PostedAt 应为零值: %v", first.PostedAt)
	}
	if first.LastReplyAt.Format(time.RFC3339) != "2026-12-30T07:00:00Z" {
		t.Errorf("最后回复时间解析错误: %v", first.LastReplyAt)
	}
	if first.Comments != 5 {
		t.Errorf("回复数解析错误: %d", first.Comments)
	}
}

func TestParseDetail(t *testing.T) {
	body, err := os.ReadFile("testdata/discussion_detail.html")
	if err != nil {
		t.Fatal(err)
	}
	detail, err := ParseDetail(body, "https://lowendtalk.com/discussion/900001/x")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail.Text, "2GB KVM") || !strings.Contains(detail.Text, "LET2026") {
		t.Errorf("正文解析错误: %q", detail.Text)
	}
	if strings.Contains(detail.Text, "GLWS") {
		t.Errorf("正文不应包含回复内容: %q", detail.Text)
	}
	if detail.PostedAt.Format(time.RFC3339) != "2026-12-30T06:00:00Z" {
		t.Errorf("首帖时间错误: %v", detail.PostedAt)
	}
	found := false
	for _, link := range detail.Links {
		if link == "https://examplehost.test/cart.php?a=add&pid=12" {
			found = true
		}
	}
	if !found {
		t.Errorf("订购链接未提取: %v", detail.Links)
	}
}

func TestFilterRecentWindow(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	posts := []Post{
		{ID: "1", PostedAt: now.Add(-2 * time.Hour)},
		{ID: "2", PostedAt: now.Add(-23 * time.Hour)},
		{ID: "3", PostedAt: now.Add(-25 * time.Hour)},
		{ID: "4"}, // 时间未知保留
	}
	recent := FilterRecent(posts, 1, now)
	if len(recent) != 3 {
		t.Fatalf("1 天窗口应保留 3 帖，得到 %d", len(recent))
	}
	for _, p := range recent {
		if p.ID == "3" {
			t.Error("超窗口帖子不应保留")
		}
	}
	if !IsStale(now.Add(-25*time.Hour), 1, now) || IsStale(time.Time{}, 1, now) {
		t.Error("IsStale 判断错误")
	}
}
