package bot

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAdminLoginAndExitsFlow(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret-pass")
	handler := NewAdminHandler()

	// 未登录访问出口页应跳转登录
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/exits", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("未登录应跳转 /login，得到 %d %s", rec.Code, rec.Header().Get("Location"))
	}

	// 错误密码
	form := url.Values{"username": {"admin"}, "password": {"wrong"}}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handler.ServeHTTP(rec, req)
	if !strings.Contains(rec.Header().Get("Location"), "err=1") {
		t.Fatalf("错误密码应返回登录错误，Location=%s", rec.Header().Get("Location"))
	}

	// 正确登录拿到 session cookie
	form.Set("password", "secret-pass")
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handler.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("登录成功应下发 session cookie")
	}
	cookie := cookies[0]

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

	// 旧出口页重定向到扫描设置锚点，导航无出口管理项
	rec = authed("GET", "/exits", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/settings/scan#exits" {
		t.Fatalf("旧出口页应重定向扫描设置，得到 %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = authed("GET", "/settings/scan", nil)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "使用代理") ||
		!strings.Contains(body, "网络出口") || !strings.Contains(body, "添加出口") ||
		!strings.Contains(body, `id="exits"`) {
		t.Fatalf("扫描设置应含网络出口分区: %d", rec.Code)
	}
	for _, f := range LoadConfig().EditableFields() {
		switch f.Key {
		case "AI_PROXY_MODE", "AI_PROXY_ID", "TG_PROXY_MODE", "TG_PROXY_ID",
			"EXIT_STRATEGY", "EXIT_PINNED_ID", "EXIT_HEALTH_INTERVAL",
			"EXIT_HEALTH_TIMEOUT", "EXIT_IP_CHECK_URL", "EXIT_LET_CHECK_URL":
			t.Fatalf("后台不应显示字段 %s", f.Key)
		}
	}
	for _, hidden := range []string{"出口策略", "direct_first", "pinned 指定出口",
		"自动健康检测间隔", "健康检测超时", "出口 IP 查询接口", "健康检测 LET 地址"} {
		if strings.Contains(body, hidden) {
			t.Fatalf("扫描设置不应显示 %s", hidden)
		}
	}
	if strings.Contains(body, `href="/exits"`) {
		t.Fatal("导航不应再有出口管理项")
	}

	// 新增出口并持久化到 config.json
	rec = authed("POST", "/exits/add", url.Values{
		"url": {"socks5://user:pass@hk.test:1080"}, "note": {"香港"}, "enabled": {"on"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("新增出口应跳转，得到 %d", rec.Code)
	}
	cfg := LoadConfig()
	if len(cfg.Exits) != 1 || cfg.Exits[0].Note != "香港" || !cfg.Exits[0].Enabled {
		t.Fatalf("出口未持久化: %+v", cfg.Exits)
	}

	// 代理开关：有启用出口默认开，关后持久化 proxy_enabled 且出口保留
	if !LoadConfig().ProxyOn() {
		t.Fatal("有启用出口时代理应默认开")
	}
	authed("POST", "/exits/proxy", url.Values{})
	if cfg := LoadConfig(); cfg.ProxyOn() || len(cfg.Exits) != 1 {
		t.Fatalf("关代理后应直连且保留出口: on=%v exits=%+v", cfg.ProxyOn(), cfg.Exits)
	}
	rec = authed("GET", "/settings/scan", nil)
	if !strings.Contains(rec.Body.String(), "exits-off") {
		t.Fatal("代理关时出口列表应置灰")
	}
	authed("POST", "/exits/proxy", url.Values{"proxy_enabled": {"on"}})
	if !LoadConfig().ProxyOn() {
		t.Fatal("开代理后应持久化为开")
	}

	// 非法代理 URL 被拒绝
	authed("POST", "/exits/add", url.Values{"url": {"ftp://bad:21"}})
	if len(LoadConfig().Exits) != 1 {
		t.Error("非法代理不应被添加")
	}

	// 设置保存优先于环境变量
	t.Setenv("AI_MODEL", "env-model")
	authed("POST", "/settings", url.Values{"AI_MODEL": {"file-model"}})
	if got := LoadConfig().AIModel; got != "file-model" {
		t.Errorf("config.json 应优先于 env，AI_MODEL=%s", got)
	}
}

func TestProjectFooterOnAdminAndLogin(t *testing.T) {
	for name, render := range map[string]func(http.ResponseWriter){
		"admin": func(w http.ResponseWriter) { renderPage(w, "仪表盘", "dashboard", "<p>内容</p>") },
		"login": func(w http.ResponseWriter) { renderLogin(w, `<div class="login-card">登录</div>`) },
	} {
		rec := httptest.NewRecorder()
		render(rec)
		body := rec.Body.String()
		for _, want := range []string{
			`© 2026 LowEndTalk_Bot</span><span aria-hidden="true">·</span><a class="github-link" href="https://github.com/gugetang/LowEndTalk_Bot" target="_blank" rel="noopener noreferrer" aria-label="GitHub"`,
			`</svg><span>GitHub</span></a>`,
			`class="project-footer"`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s 页应包含页脚 %s", name, want)
			}
		}
	}
}

func TestAIPresetSelectFieldHTML(t *testing.T) {
	// 接口地址：真 select + 全部预设 + 自定义，同步脚本只输出一次
	base := fieldHTML(FieldMeta{Key: "AI_BASE_URL", Label: "接口地址", Kind: "string", Value: "https://api.openai.com/v1"})
	for _, want := range []string{`<select id="sel-AI_BASE_URL"`, `<option value="https://api.openai.com/v1" selected>`, `<option value="https://openrouter.ai/api/v1">`, `<option value="https://api.groq.com/openai/v1">`, `<option value="__custom__">自定义…</option>`, `<input name="AI_BASE_URL"`, `function presetSync`} {
		if !strings.Contains(base, want) {
			t.Errorf("接口地址字段应包含 %s，得到 %s", want, base)
		}
	}
	if strings.Contains(base, "<datalist") {
		t.Errorf("不应再用 datalist，得到 %s", base)
	}
	// 主模型未设置（无接口上下文按默认 OpenAI）：只显示 OpenAI 模型，选中「未设置」，input 隐藏
	main := fieldHTML(FieldMeta{Key: "AI_MODEL", Label: "主模型", Kind: "string"})
	for _, want := range []string{`<select id="sel-AI_MODEL"`, `<option value="" selected>（未设置，默认 gpt-5.2）</option>`, `<option value="gpt-5.2">`, `<option value="o4-mini">`, `placeholder="gpt-5.2"`, `style="display:none"`} {
		if !strings.Contains(main, want) {
			t.Errorf("主模型字段应包含 %s，得到 %s", want, main)
		}
	}
	if strings.Contains(main, "deepseek-chat") || strings.Contains(main, "gemini-2.5-pro") {
		t.Errorf("OpenAI 接口下不应出现其他接口模型，得到 %s", main)
	}
	if strings.Contains(main, "function presetSync") {
		t.Errorf("同步脚本只应输出一次，得到 %s", main)
	}
	// 备用模型已存预设值：选中该预设
	fb := fieldHTML(FieldMeta{Key: "AI_MODEL_FALLBACKS", Label: "备用模型", Kind: "string", Value: "gpt-5.4-mini"})
	if !strings.Contains(fb, `<option value="gpt-5.4-mini" selected>`) || !strings.Contains(fb, `placeholder="gpt-5.4-mini"`) {
		t.Errorf("备用模型应选中已存预设，得到 %s", fb)
	}
	// 已存值不在预设里：自动选中自定义并回填、input 可见
	saved := fieldHTML(FieldMeta{Key: "AI_MODEL", Label: "主模型", Kind: "string", Value: "my-model"})
	if !strings.Contains(saved, `<option value="__custom__" selected>`) || !strings.Contains(saved, `value="my-model"`) || strings.Contains(saved, `style="display:none"`) {
		t.Errorf("自定义已存值应选中自定义并回填可见，得到 %s", saved)
	}
	// 联动：DeepSeek 接口下主/备用只显示 DeepSeek 模型，默认提示不再是 gpt
	ds := fieldHTMLWithBase(FieldMeta{Key: "AI_MODEL", Label: "主模型", Kind: "string"}, "https://api.deepseek.com/v1")
	for _, want := range []string{`（未设置，默认 deepseek-chat）`, `<option value="deepseek-chat">`, `<option value="deepseek-reasoner">`, `placeholder="deepseek-chat"`} {
		if !strings.Contains(ds, want) {
			t.Errorf("DeepSeek 主模型应包含 %s，得到 %s", want, ds)
		}
	}
	if strings.Contains(ds, "gpt-") {
		t.Errorf("DeepSeek 接口下不应出现 GPT 模型，得到 %s", ds)
	}
	dsFb := fieldHTMLWithBase(FieldMeta{Key: "AI_MODEL_FALLBACKS", Label: "备用模型", Kind: "string"}, "https://api.deepseek.com/v1")
	if !strings.Contains(dsFb, `（未设置，默认 deepseek-reasoner）`) || !strings.Contains(dsFb, `placeholder="deepseek-reasoner"`) {
		t.Errorf("DeepSeek 备用模型默认应为 deepseek-reasoner，得到 %s", dsFb)
	}
	// 已存 DeepSeek 模型回填选中，不被覆盖
	dsSaved := fieldHTMLWithBase(FieldMeta{Key: "AI_MODEL", Label: "主模型", Kind: "string", Value: "deepseek-reasoner"}, "https://api.deepseek.com/v1")
	if !strings.Contains(dsSaved, `<option value="deepseek-reasoner" selected>`) {
		t.Errorf("已存模型应回填选中，得到 %s", dsSaved)
	}
	// 自定义接口：显示全部预设模型
	custom := fieldHTMLWithBase(FieldMeta{Key: "AI_MODEL", Label: "主模型", Kind: "string"}, "https://my.example.com/v1")
	for _, want := range []string{`<option value="gpt-5.2">`, `<option value="deepseek-chat">`, `<option value="gemini-2.5-pro">`, `<option value="grok-4">`} {
		if !strings.Contains(custom, want) {
			t.Errorf("自定义接口应显示全部预设 %s，得到 %s", want, custom)
		}
	}
	// 联动脚本含接口->模型映射与自动选首/次模型
	if !strings.Contains(base, "AI_PROVIDERS") || !strings.Contains(base, `"https://api.deepseek.com/v1":["deepseek-chat","deepseek-reasoner"]`) || !strings.Contains(base, "aiLinkModels") {
		t.Errorf("接口字段应输出联动脚本，得到 %s", base)
	}
}

func TestDashboardStackedLayout(t *testing.T) {
	if !strings.Contains(adminCSS, ".dashboard-stack{display:grid;grid-template-columns:1fr;gap:16px}") {
		t.Fatal("仪表盘 Engine 状态与最近推送应上下单列布局")
	}
	if strings.Contains(adminCSS, ".cols") || strings.Contains(adminCSS, "1fr 1.4fr") {
		t.Fatal("仪表盘不应保留左右两栏布局")
	}
}

func TestStatCardsLayout(t *testing.T) {
	for _, want := range []string{
		".stats{display:grid;grid-template-columns:repeat(4,minmax(0,1fr))",
		".stat-value{font-size:36px",
		".stat-icon.blue{",
		".scan-bar span{",
		".stat-sub{color:var(--muted2);font-size:12px;margin-top:auto",
		".stats{grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:10px}",
	} {
		if !strings.Contains(adminCSS, want) {
			t.Fatalf("统计卡样式缺少 %q", want)
		}
	}
	html := statCard("今日推送", "3", "条", "最近推送 12-30 18:00", "dot-ok")
	for _, want := range []string{"stat-icon blue", "stat-label", "dot dot-ok", "stat-value\">3", "stat-unit\">条", "stat-sub\">最近推送"} {
		if !strings.Contains(html, want) {
			t.Fatalf("统计卡 HTML 缺少 %q: %s", want, html)
		}
	}
}

func TestLogsPageOnlyRuntimeLog(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret-pass")
	handler := NewAdminHandler()
	form := url.Values{"username": {"admin"}, "password": {"secret-pass"}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handler.ServeHTTP(rec, req)
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("登录应下发 session cookie")
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/logs", nil)
	req.AddCookie(cookies[0])
	handler.ServeHTTP(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "运行日志") || !strings.Contains(body, "自动刷新") {
		t.Fatalf("日志页应只含运行日志，code=%d", rec.Code)
	}
	for _, banned := range []string{"推送历史", "历史记录", "失败待重试", "Engine</h2>", "日志级别", "LOG_LEVEL"} {
		if strings.Contains(body, banned) {
			t.Fatalf("日志页不应包含 %q", banned)
		}
	}
}

func TestThemeToggle(t *testing.T) {
	for _, want := range []string{`html[data-theme="light"]`, "--bg:#f4f6f9", ".theme-btn"} {
		if !strings.Contains(adminCSS, want) {
			t.Fatalf("adminCSS 应包含 %q", want)
		}
	}
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret-pass")
	handler := NewAdminHandler()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("GET", "/login", nil))
	body := rec.Body.String()
	for _, want := range []string{"let-theme", "prefers-color-scheme", "toggleTheme", "theme-btn"} {
		if !strings.Contains(body, want) {
			t.Fatalf("登录页应包含主题切换 %q", want)
		}
	}
}

func TestTelegramSettingsTestButton(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret-pass")
	t.Setenv("TG_BOT_TOKEN", "saved-token")
	t.Setenv("TG_CHAT_ID", "111")
	handler := NewAdminHandler()

	// 未登录调测试接口应跳转登录
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST", "/settings/telegram/test", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("未登录测试应跳转 /login，得到 %d %s", rec.Code, rec.Header().Get("Location"))
	}

	form := url.Values{"username": {"admin"}, "password": {"secret-pass"}}
	rec = httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	handler.ServeHTTP(rec, req)
	cookie := rec.Result().Cookies()[0]
	authed := func(method, path string, body url.Values) *httptest.ResponseRecorder {
		reader := strings.NewReader("")
		if body != nil {
			reader = strings.NewReader(body.Encode())
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Telegram/AI/扫描页：保存按钮在卡片内右下角，无单独说明卡片；Telegram 有测试按钮
	for _, path := range []string{"/settings/telegram", "/settings/ai", "/settings/scan"} {
		body := authed("GET", path, nil).Body.String()
		if !strings.Contains(body, `<div class="actions actions-right">`) ||
			!strings.Contains(body, `>保存设置</button></div></div>`) {
			t.Fatalf("%s 保存按钮应在卡片右下角", path)
		}
		if strings.Contains(body, "保存到 data/config.json") {
			t.Fatalf("%s 不应有单独保存说明卡片", path)
		}
	}
	tgBody := authed("GET", "/settings/telegram", nil).Body.String()
	if !strings.Contains(tgBody, `formaction="/settings/telegram/test">测试 Telegram</button>`) {
		t.Fatal("Telegram 页应有测试按钮")
	}

	// 测试发送 mock：表单新值优先，Token 留空用已保存值
	var gotCfg *Config
	old := sendTelegramForTest
	defer func() { sendTelegramForTest = old }()
	sendTelegramForTest = func(_ context.Context, cfg *Config, _ *ExitManager, _ string) error {
		gotCfg = cfg
		return nil
	}
	rec = authed("POST", "/settings/telegram/test", url.Values{
		"TG_BOT_TOKEN": {""}, "TG_CHAT_ID": {"222"}, "TG_DISABLE_WEB_PREVIEW": {"on"},
	})
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "/settings/telegram?msg=") ||
		!strings.Contains(loc, url.QueryEscape("测试消息已发送")) {
		t.Fatalf("测试成功应回页面提示，Location=%s", loc)
	}
	if gotCfg == nil || gotCfg.TGBotToken != "saved-token" || gotCfg.TGChatID != "222" || !gotCfg.TGDisableWebPreview {
		t.Fatalf("测试应使用表单当前值/已保存 Token，cfg=%+v", gotCfg)
	}

	// 失败原因回页面
	sendTelegramForTest = func(_ context.Context, _ *Config, _ *ExitManager, _ string) error {
		return errors.New("chat not found")
	}
	rec = authed("POST", "/settings/telegram/test", url.Values{})
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, url.QueryEscape("测试失败")) ||
		!strings.Contains(loc, "chat+not+found") {
		t.Fatalf("测试失败应显示原因，Location=%s", loc)
	}
}
