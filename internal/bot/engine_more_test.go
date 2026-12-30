package bot

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testCfg() *Config {
	cfg := defaultConfig()
	cfg.ExtractMode = "none" // 引擎测试不走翻译/AI，避免真实请求与限速等待
	cfg.FetchDelayMinMS, cfg.FetchDelayMaxMS = 0, 0
	cfg.TGBotToken = "test-token"
	cfg.TGChatID = "-100123"
	return cfg
}

var testNow = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func TestScanFeedModeAutoMerge(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	listHTML, _ := os.ReadFile("testdata/offers_list.html")
	feedXML, _ := os.ReadFile("testdata/feed.xml")
	detailHTML, _ := os.ReadFile("testdata/discussion_detail.html")
	var telegramCalls atomic.Int32
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				telegramCalls.Add(1)
				return textResponse(200, `{"ok":true}`), nil
			case strings.HasSuffix(r.URL.Path, "/feed.rss"):
				return textResponse(200, string(feedXML)), nil
			case r.URL.Path == "/categories/offers":
				return textResponse(200, string(listHTML)), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, string(detailHTML)), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)
	cfg := testCfg() // auto: feed + HTML 合并
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	// feed 3 条 + list 3 条合并去重：900001/900002 重合，900003 feed 独有，800000 list 独有
	if result.Found != 4 {
		t.Fatalf("合并去重后应为 4 帖: %+v", result)
	}
	// 窗口内：900001/900002（feed 时间），900003 发帖 12-28 超 1 天窗口，800000 过期
	if result.Pushed != 2 || telegramCalls.Load() != 2 {
		t.Fatalf("应推送 2 条: %+v telegram=%d", result, telegramCalls.Load())
	}
}

func TestScanFeedFallbackToHTML(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	listHTML, _ := os.ReadFile("testdata/offers_list.html")
	detailHTML, _ := os.ReadFile("testdata/discussion_detail.html")
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				return textResponse(200, `{"ok":true}`), nil
			case strings.HasSuffix(r.URL.Path, "/feed.rss"):
				return textResponse(500, "feed down"), nil
			case strings.Contains(r.URL.Path, "/categories/offers"):
				return textResponse(200, string(listHTML)), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, string(detailHTML)), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)
	cfg := testCfg()
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if result.Found != 3 || result.Pushed != 2 {
		t.Fatalf("feed 失败应回退 HTML: %+v", result)
	}
}

func TestScanPaginationAndStaleStop(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	detailHTML, _ := os.ReadFile("testdata/discussion_detail.html")
	page1 := `<ul>
	<li id="Discussion_910001" class="Item ItemDiscussion"><div class="Title"><a href="/discussion/910001/a">HostA $10/year</a></div>
	<div class="Meta"><span class="MItem DiscussionAuthor"><a href="/profile/A">A</a></span>
	<span class="MItem LastCommentDate"><time datetime="2026-12-30T08:00:00+00:00">8AM</time></span></div></li></ul>
	<a href="https://lowendtalk.com/categories/offers/p2">2</a>`
	page2 := `<ul>
	<li id="Discussion_910002" class="Item ItemDiscussion"><div class="Title"><a href="/discussion/910002/b">HostB $11/year</a></div>
	<div class="Meta"><span class="MItem DiscussionAuthor"><a href="/profile/B">B</a></span>
	<span class="MItem LastCommentDate"><time datetime="2026-12-30T07:00:00+00:00">7AM</time></span></div></li></ul>
	<a href="https://lowendtalk.com/categories/offers/p3">3</a>`
	var pageFetches []string
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				return textResponse(200, `{"ok":true}`), nil
			case r.URL.Path == "/categories/offers":
				pageFetches = append(pageFetches, r.URL.Path)
				return textResponse(200, page1), nil
			case r.URL.Path == "/categories/offers/p2":
				pageFetches = append(pageFetches, r.URL.Path)
				return textResponse(200, page2), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, string(detailHTML)), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)
	cfg := testCfg()
	cfg.FeedMode = "html"
	cfg.LETMaxPages = 2
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if result.Found != 2 || result.Pushed != 2 || len(pageFetches) != 2 {
		t.Fatalf("应翻 2 页推 2 条: %+v pages=%v", result, pageFetches)
	}
	// 整页过期则停翻页
	stale := []Post{
		{ID: "1", LastReplyAt: testNow.Add(-72 * time.Hour)},
		{ID: "2", Pinned: true, LastReplyAt: testNow.Add(-720 * time.Hour)},
	}
	if !pageAllStale(stale, 1, testNow) {
		t.Error("整页非置顶过期应判停")
	}
	stale[0].LastReplyAt = testNow
	if pageAllStale(stale, 1, testNow) {
		t.Error("有新帖不应判停")
	}
}

func TestScanMultiCategoryAndNonOfferSkip(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	detailHTML, _ := os.ReadFile("testdata/discussion_detail.html")
	mkList := func(id, title string) string {
		return fmt.Sprintf(`<ul><li id="Discussion_%s" class="Item ItemDiscussion">
		<div class="Title"><a href="/discussion/%s/x">%s</a></div>
		<div class="Meta"><span class="MItem DiscussionAuthor"><a href="/profile/A">A</a></span>
		<span class="MItem LastCommentDate"><time datetime="2026-12-30T08:00:00+00:00">8AM</time></span></div></li></ul>`, id, id, title)
	}
	var telegramCalls atomic.Int32
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				telegramCalls.Add(1)
				return textResponse(200, `{"ok":true}`), nil
			case r.URL.Path == "/categories/offers":
				return textResponse(200, mkList("920001", "HostA $10/year")), nil
			case r.URL.Path == "/categories/shared-hosting-offers":
				return textResponse(200, mkList("920002", "[Request] looking for hosting")), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, string(detailHTML)), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)
	cfg := testCfg()
	cfg.FeedMode = "html"
	cfg.LETCategories = "https://lowendtalk.com/categories/offers,https://lowendtalk.com/categories/shared-hosting-offers"
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if result.Found != 2 || result.Pushed != 1 || result.SkippedNonOffer != 1 {
		t.Fatalf("多分类+非优惠跳过错误: %+v", result)
	}
	if !state.IsProcessed("920002") {
		t.Error("非优惠帖应 MarkSeen")
	}
}

func TestScanRepushOnEdit(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	listHTML := `<ul><li id="Discussion_930001" class="Item ItemDiscussion">
	<div class="Title"><a href="/discussion/930001/x">HostA $10/year</a></div>
	<div class="Meta"><span class="MItem DiscussionAuthor"><a href="/profile/A">A</a></span>
	<span class="MItem LastCommentDate"><time datetime="2026-12-30T08:00:00+00:00">8AM</time></span></div></li></ul>`
	detailV1 := `<div id="Discussion_930001" class="Item ItemDiscussion">
	<div class="Meta DiscussionMeta"><span class="MItem DateCreated"><time datetime="2026-12-30T06:00:00+00:00">6AM</time></span></div>
	<div class="Message userContent"><p>HostA 1GB $10/year order https://a.test/cart?pid=1</p></div></div>`
	detailV2 := `<div id="Discussion_930001" class="Item ItemDiscussion">
	<div class="Meta DiscussionMeta"><span class="MItem DateCreated"><time datetime="2026-12-30T06:00:00+00:00">6AM</time></span>
	<span title="Edited December 30, 2026 11:00AM by A" class="DateUpdated">edited</span></div>
	<div class="Message userContent"><p>HostA 2GB $8/year order https://a.test/cart?pid=1</p></div></div>`
	detail := detailV1
	var telegramCalls atomic.Int32
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				telegramCalls.Add(1)
				return textResponse(200, `{"ok":true}`), nil
			case strings.Contains(r.URL.Path, "/categories/offers"):
				return textResponse(200, listHTML), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, detail), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)
	cfg := testCfg()
	cfg.FeedMode = "html"
	cfg.RepushOnEdit = true
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	scan := func() *ScanResult {
		result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: testNow})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if r := scan(); r.Pushed != 1 || telegramCalls.Load() != 1 {
		t.Fatalf("首推错误: %+v", r)
	}
	// 未编辑：不重推（重启重载状态也不重复推）
	state = LoadState()
	em.State = state
	if r := scan(); r.Pushed != 0 || telegramCalls.Load() != 1 {
		t.Fatalf("未编辑不应重推: %+v telegram=%d", r, telegramCalls.Load())
	}
	// 编辑且正文变化：重推一次
	detail = detailV2
	if r := scan(); r.Repushed != 1 || telegramCalls.Load() != 2 {
		t.Fatalf("编辑后应重推: %+v telegram=%d", r, telegramCalls.Load())
	}
	// 同一编辑版本再扫：不重复重推
	if r := scan(); r.Pushed != 0 || telegramCalls.Load() != 2 {
		t.Fatalf("同一版本不应重复重推: %+v", r)
	}
	// 关闭重推：即使再编辑也不推
	cfg.RepushOnEdit = false
	detail = strings.Replace(detailV2, "$8/year", "$7/year", 1)
	detail = strings.Replace(detail, "11:00AM", "11:30AM", 1)
	if r := scan(); r.Pushed != 0 || telegramCalls.Load() != 2 {
		t.Fatalf("关闭重推不应推: %+v", r)
	}
}

func TestScanRetryBackoffSkip(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	listHTML, _ := os.ReadFile("testdata/offers_list.html")
	detailHTML, _ := os.ReadFile("testdata/discussion_detail.html")
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				return textResponse(200, `{"ok":true}`), nil
			case strings.Contains(r.URL.Path, "/categories/offers"):
				return textResponse(200, string(listHTML)), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, string(detailHTML)), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)
	cfg := testCfg()
	cfg.FeedMode = "html"
	state := LoadState()
	state.RecordFailureAt("900001", testNow) // 退避到 +5min
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if result.SkippedRetry != 1 || result.Pushed != 1 {
		t.Fatalf("退避帖应跳过、其余正常推: %+v", result)
	}
	// 退避到期后可重试
	result, err = ScanOnce(context.Background(), cfg, state, em,
		ScanOptions{Now: testNow.Add(6 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 1 {
		t.Fatalf("退避到期应重试推送: %+v", result)
	}
}
