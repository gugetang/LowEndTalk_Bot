package bot

import (
	"context"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestScanOnceDryRunAndDedup(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	listHTML, _ := os.ReadFile("testdata/offers_list.html")
	detailHTML, _ := os.ReadFile("testdata/discussion_detail.html")
	var telegramCalls atomic.Int32
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				telegramCalls.Add(1)
				return textResponse(200, `{"ok":true}`), nil
			case strings.Contains(r.URL.Path, "/categories/offers"):
				return textResponse(200, string(listHTML)), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, string(detailHTML)), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)

	cfg := defaultConfig()
	cfg.ExtractMode = "none" // 引擎测试不走翻译/AI，避免真实请求与限速等待
	cfg.FetchDelayMinMS, cfg.FetchDelayMaxMS = 0, 0
	cfg.PostLookbackDays = 1
	cfg.TGBotToken = "test-token"
	cfg.TGChatID = "-100123"
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	// dry-run：窗口内 2 帖（旧帖被时间窗口过滤），不推送不记去重
	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{DryRun: true, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if result.Found != 3 || result.Recent != 2 || result.Pushed != 2 || telegramCalls.Load() != 0 {
		t.Fatalf("dry-run 结果错误: %+v telegram=%d", result, telegramCalls.Load())
	}

	// 正式扫描：推送 2 条
	result, err = ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 2 || telegramCalls.Load() != 2 {
		t.Fatalf("正式扫描应推送 2 条: %+v telegram=%d", result, telegramCalls.Load())
	}

	// 再次扫描：全部去重，不重复推送
	result, err = ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 0 || telegramCalls.Load() != 2 {
		t.Fatalf("去重失败，重复推送: %+v telegram=%d", result, telegramCalls.Load())
	}
}

func TestScanOnceBlocked(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			return textResponse(403, "Just a moment... challenge"), nil
		},
	}, &attempts)
	cfg := defaultConfig()
	cfg.ExtractMode = "none" // 引擎测试不走翻译/AI，避免真实请求与限速等待
	cfg.FetchDelayMinMS, cfg.FetchDelayMaxMS = 0, 0
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Blocked {
		t.Fatalf("全部出口被拦截时 Blocked 应为 true: %+v", result)
	}
	if state.Engine().Status != "blocked" {
		t.Errorf("engine 状态应为 blocked，得到 %s", state.Engine().Status)
	}
}
