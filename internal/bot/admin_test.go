package bot

import (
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

	// 出口页可打开
	rec = authed("GET", "/exits", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "出口管理") {
		t.Fatalf("出口页打开失败: %d", rec.Code)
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

func TestAIModelPresetsFieldHTML(t *testing.T) {
	main := fieldHTML(FieldMeta{Key: "AI_MODEL", Label: "主模型", Kind: "string"})
	for _, want := range []string{`list="ai-model-presets"`, `placeholder="gpt-5.2"`, `<datalist id="ai-model-presets">`, `<option value="gpt-5.4-mini">`, `<option value="deepseek-chat">`, `<option value="gemini-2.5-pro">`} {
		if !strings.Contains(main, want) {
			t.Errorf("主模型字段应包含 %s，得到 %s", want, main)
		}
	}
	fb := fieldHTML(FieldMeta{Key: "AI_MODEL_FALLBACKS", Label: "备用模型", Kind: "string"})
	if !strings.Contains(fb, `list="ai-model-presets"`) || !strings.Contains(fb, `placeholder="gpt-5.4-mini"`) {
		t.Errorf("备用模型字段应带 datalist 和 placeholder，得到 %s", fb)
	}
	if strings.Contains(fb, "<datalist") {
		t.Errorf("datalist 只应输出一次，备用字段不应重复，得到 %s", fb)
	}
	saved := fieldHTML(FieldMeta{Key: "AI_MODEL", Label: "主模型", Kind: "string", Value: "my-model"})
	if !strings.Contains(saved, `value="my-model"`) || strings.Contains(saved, "placeholder=") {
		t.Errorf("已存配置不应被 placeholder 覆盖，得到 %s", saved)
	}
}
