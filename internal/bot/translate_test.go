package bot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mockTranslate 起一个谷歌翻译 gtx 格式的 mock 服务，记录收到的 q。
func mockTranslate(t *testing.T, fail bool) (*httptest.Server, *[]string) {
	t.Helper()
	var queries []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		q := r.URL.Query()
		if q.Get("client") != "gtx" || q.Get("tl") != "zh-CN" {
			t.Errorf("翻译参数错误: %s", r.URL.RawQuery)
		}
		queries = append(queries, q.Get("q"))
		_ = json.NewEncoder(w).Encode([]any{
			[]any{[]any{"译:" + q.Get("q"), q.Get("q"), nil, nil, 1}},
			nil, "en",
		})
	}))
	oldEndpoint, oldInterval := translateEndpoint, translateMinInterval
	translateEndpoint, translateMinInterval = server.URL, 0
	t.Cleanup(func() {
		server.Close()
		translateEndpoint, translateMinInterval = oldEndpoint, oldInterval
	})
	return server, &queries
}

func TestExtractOfferTranslateMode(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	_, queries := mockTranslate(t, false)
	cfg := defaultConfig()
	cfg.ExtractMode = "translate"
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	post := Post{Title: "Cheap VPS in Frankfurt $12/year", Author: "ExampleHost",
		URL: "https://lowendtalk.com/discussion/1/x"}
	detail := &Detail{Text: "Great deal, 2GB RAM for $12/year.",
		Links: []string{"https://host.test/cart.php?pid=1"}}
	info := ExtractOffer(context.Background(), cfg, em, post, detail)
	if info.Source != "translate" {
		t.Fatalf("应为 translate 来源: %+v", info)
	}
	if info.Title != "译:Cheap VPS in Frankfurt $12/year" {
		t.Errorf("标题应译成中文: %s", info.Title)
	}
	if !strings.HasPrefix(info.Summary, "译:Great deal") {
		t.Errorf("摘要应译成中文: %s", info.Summary)
	}
	if info.Merchant != "ExampleHost" || info.Price != "$12/year" ||
		info.OrderURL != "https://host.test/cart.php?pid=1" {
		t.Errorf("纯文本提取字段错误: %+v", info)
	}
	if len(*queries) != 2 {
		t.Errorf("应翻译标题+摘要共 2 次，得到 %v", *queries)
	}
	// 推送消息用译后标题
	if msg := FormatMessage(post, info); !strings.Contains(msg, "<b>译:Cheap VPS") {
		t.Errorf("推送应使用译后标题: %s", msg)
	}
}

func TestExtractOfferTranslateFailureFallsBack(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	mockTranslate(t, true)
	cfg := defaultConfig()
	cfg.ExtractMode = "translate"
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	info := ExtractOffer(context.Background(), cfg, em,
		Post{Title: "Cheap VPS", Author: "ExampleHost"},
		&Detail{Text: "Great deal in Frankfurt."})
	if info.Source != "fallback" || info.Title != "" ||
		!strings.Contains(info.Summary, "Frankfurt") {
		t.Errorf("翻译失败应降级原文不阻塞: %+v", info)
	}
}

func TestExtractOfferNoneModeSkipsTranslateAndAI(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	_, queries := mockTranslate(t, false)
	cfg := defaultConfig()
	cfg.ExtractMode = "none"
	cfg.AIAPIKey = "should-not-be-used"
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	info := ExtractOffer(context.Background(), cfg, em,
		Post{Title: "Cheap VPS $12/year", Author: "ExampleHost"},
		&Detail{Text: "Great deal."})
	if info.Source != "fallback" || info.Title != "" || len(*queries) != 0 {
		t.Errorf("none 模式应纯文本且不调翻译: %+v queries=%v", info, *queries)
	}
}

func TestExtractModeConfigSaveAndEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	// 默认 auto，env 可配
	if got := LoadConfig().ExtractModeNormalized(); got != "auto" {
		t.Errorf("默认提取方式应为 auto，得到 %s", got)
	}
	t.Setenv("EXTRACT_MODE", "translate")
	if got := LoadConfig().ExtractModeNormalized(); got != "translate" {
		t.Errorf("EXTRACT_MODE env 应生效，得到 %s", got)
	}
	// 后台保存写 extract_mode 键，优先于 env
	if err := SaveConfigUpdates(map[string]any{"extract_mode": "none"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if !strings.Contains(string(data), `"extract_mode": "none"`) {
		t.Errorf("config.json 应存 extract_mode，得到 %s", data)
	}
	if got := LoadConfig().ExtractModeNormalized(); got != "none" {
		t.Errorf("config.json extract_mode 应优先于 env，得到 %s", got)
	}
	// 非法值按 auto
	cfg := defaultConfig()
	cfg.ExtractMode = "bogus"
	if got := cfg.ExtractModeNormalized(); got != "auto" {
		t.Errorf("非法提取方式应按 auto，得到 %s", got)
	}
}

func TestExtractModeSettingsPageAndSave(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret-pass")
	handler := NewAdminHandler()
	form := url.Values{"username": {"admin"}, "password": {"secret-pass"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	cookie := rec.Result().Cookies()[0]
	authed := func(method, path string, body url.Values) *httptest.ResponseRecorder {
		var reader *strings.Reader
		if body != nil {
			reader = strings.NewReader(body.Encode())
		} else {
			reader = strings.NewReader("")
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	// AI 设置页顶部有提取方式下拉三选项 + 隐藏 AI 字段脚本
	rec = authed("GET", "/settings/ai", nil)
	body := rec.Body.String()
	for _, want := range []string{
		`<select name="EXTRACT_MODE" id="sel-EXTRACT_MODE"`,
		`<option value="auto" selected>`, `<option value="ai">`, `<option value="translate">`, `<option value="none">`,
		`function extractModeSync`, `input[name^="AI_"]`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("AI 设置页应包含 %s", want)
		}
	}
	if strings.Index(body, "EXTRACT_MODE") > strings.Index(body, "AI_BASE_URL") {
		t.Error("提取方式应在 AI 接口字段之前")
	}
	// 保存切换到 translate，config.json 存 extract_mode
	authed("POST", "/settings/ai", url.Values{
		"_scope": {"AI 提取"}, "EXTRACT_MODE": {"translate"},
	})
	if got := LoadConfig().ExtractModeNormalized(); got != "translate" {
		t.Errorf("保存后提取方式应为 translate，得到 %s", got)
	}
	rec = authed("GET", "/settings/ai", nil)
	if !strings.Contains(rec.Body.String(), `<option value="translate" selected>`) {
		t.Error("重新打开应选中 translate")
	}
	// 非法值保存按 auto
	authed("POST", "/settings/ai", url.Values{
		"_scope": {"AI 提取"}, "EXTRACT_MODE": {"bogus"},
	})
	if got := LoadConfig().ExtractModeNormalized(); got != "auto" {
		t.Errorf("非法值应存 auto，得到 %s", got)
	}
}

// mockAI 起 OpenAI 兼容 mock，fail 时返回 500。
func mockAI(t *testing.T, fail bool) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{
					"content": `{"is_offer":true,"merchant":"ExampleHost","plan":"2GB KVM","price":"$12/年","summary":"法兰克福特价"}`,
				}},
			},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

func TestExtractOfferAutoChain(t *testing.T) {
	post := Post{Title: "Cheap VPS $12/year", Author: "ExampleHost"}
	detail := &Detail{Text: "Great deal in Frankfurt."}

	// 自动 + 无 Key -> 谷歌翻译
	t.Setenv("DATA_DIR", t.TempDir())
	_, queries := mockTranslate(t, false)
	cfg := defaultConfig() // 默认 auto，无 Key
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	if info := ExtractOffer(context.Background(), cfg, em, post, detail); info.Source != "translate" {
		t.Errorf("自动无 Key 应走谷歌翻译: %+v", info)
	}
	if len(*queries) != 2 {
		t.Errorf("应翻译标题+摘要，得到 %v", *queries)
	}

	// 自动 + AI 成功 -> 用 AI，不调翻译
	aiServer := mockAI(t, false)
	cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, cfg.AIMaxRetries = aiServer.URL+"/v1", "k", "m", 1
	before := len(*queries)
	if info := ExtractOffer(context.Background(), cfg, em, post, detail); info.Source != "ai" {
		t.Errorf("自动 AI 成功应用 AI: %+v", info)
	}
	if len(*queries) != before {
		t.Error("AI 成功不应调翻译")
	}

	// 自动 + AI 失败 -> 谷歌翻译
	aiFail := mockAI(t, true)
	cfg.AIBaseURL = aiFail.URL + "/v1"
	if info := ExtractOffer(context.Background(), cfg, em, post, detail); info.Source != "translate" {
		t.Errorf("自动 AI 失败应走谷歌翻译: %+v", info)
	}
}

func TestExtractOfferAutoBothFailOriginal(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	mockTranslate(t, true)
	aiFail := mockAI(t, true)
	cfg := defaultConfig()
	cfg.AIBaseURL, cfg.AIAPIKey, cfg.AIModel, cfg.AIMaxRetries = aiFail.URL+"/v1", "k", "m", 1
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	info := ExtractOffer(context.Background(), cfg, em,
		Post{Title: "Cheap VPS", Author: "ExampleHost"},
		&Detail{Text: "Great deal in Frankfurt."})
	if info.Source != "fallback" || info.Title != "" ||
		!strings.Contains(info.Summary, "Frankfurt") {
		t.Errorf("自动双失败应原文推送: %+v", info)
	}
}

func TestExtractOfferOnlyAINoTranslate(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	_, queries := mockTranslate(t, false)
	cfg := defaultConfig()
	cfg.ExtractMode = "ai" // 无 Key
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	info := ExtractOffer(context.Background(), cfg, em,
		Post{Title: "Cheap VPS", Author: "ExampleHost"},
		&Detail{Text: "Great deal."})
	if info.Source != "fallback" || len(*queries) != 0 {
		t.Errorf("仅AI无 Key 应降级纯文本且不调翻译: %+v queries=%v", info, *queries)
	}
}
