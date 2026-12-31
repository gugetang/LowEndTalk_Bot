package bot

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestGenerateNodeAtlasTokenFormat(t *testing.T) {
	a, err := generateNodeAtlasToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := generateNodeAtlasToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 64 {
		t.Fatalf("Token 应为 32 字节 hex（64 字符），得到 %d 字符", len(a))
	}
	raw, err := hex.DecodeString(a)
	if err != nil || len(raw) != 32 {
		t.Fatalf("Token 应可 hex 解码为 32 字节: len=%d err=%v", len(raw), err)
	}
	if a == b {
		t.Fatal("两次生成的 Token 不应相同")
	}
}

// naTokenAdmin 登录后台并返回带 session 的请求 helper。
func naTokenAdmin(t *testing.T) func(method, path string, body url.Values) *httptest.ResponseRecorder {
	t.Helper()
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret-pass")
	handler := NewAdminHandler()
	form := url.Values{"username": {"admin"}, "password": {"secret-pass"}}
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("登录应拿到 session cookie")
	}
	return func(method, path string, body url.Values) *httptest.ResponseRecorder {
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
}

var naTokenOnceRe = regexp.MustCompile(`id="nodeatlas-new-token" readonly value="([0-9a-f]{64})"`)

func TestNodeAtlasTokenGenerateDeleteFlow(t *testing.T) {
	t.Setenv("NODEATLAS_INGEST_TOKEN", "")
	authed := naTokenAdmin(t)

	body := authed("GET", "/settings/telegram", nil).Body.String()
	for _, want := range []string{"生成 Token", "删除 Token", "Token 状态：未设置"} {
		if !strings.Contains(body, want) {
			t.Errorf("NodeAtlas 卡片缺 %q", want)
		}
	}

	// 未登录生成应跳登录且不保存
	handler := NewAdminHandler()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest("POST",
		"/settings/telegram/nodeatlas-token/generate", nil))
	if rec.Code != http.StatusSeeOther || LoadConfig().NodeAtlasToken != "" {
		t.Fatalf("未登录生成应 303 且不保存: code=%d", rec.Code)
	}

	// 生成：直接保存 + 一次性显示可复制
	rec = authed("POST", "/settings/telegram/nodeatlas-token/generate", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("生成应 200，得到 %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("一次性 Token 响应应 no-store，得到 %q", rec.Header().Get("Cache-Control"))
	}
	m := naTokenOnceRe.FindStringSubmatch(rec.Body.String())
	if m == nil || !strings.Contains(rec.Body.String(), "只显示这一次") ||
		!strings.Contains(rec.Body.String(), "copyNodeAtlasToken") {
		t.Fatal("生成响应应一次性显示 64 位 hex Token 并可复制")
	}
	token := m[1]
	if LoadConfig().NodeAtlasToken != token {
		t.Fatal("生成后应直接保存为生效 Token")
	}

	// 之后 GET 不回显；secret 留空保存不修改
	body = authed("GET", "/settings/telegram", nil).Body.String()
	if strings.Contains(body, token) {
		t.Fatal("生成后设置页不应再回显 Token")
	}
	if !strings.Contains(body, "Token 状态：已设置（后台保存") {
		t.Fatal("生成后应显示已设置（后台保存）")
	}
	authed("POST", "/settings/telegram", url.Values{
		"_scope":                 {"Telegram 推送,NodeAtlas 推送"},
		"NODEATLAS_ENABLED":      {"on"},
		"NODEATLAS_URL":          {"http://127.0.0.1:9999"},
		"NODEATLAS_INGEST_TOKEN": {""},
	})
	if LoadConfig().NodeAtlasToken != token {
		t.Fatal("secret 字段留空保存不应修改 Token")
	}

	// 再次生成覆盖旧值
	rec = authed("POST", "/settings/telegram/nodeatlas-token/generate", nil)
	m = naTokenOnceRe.FindStringSubmatch(rec.Body.String())
	if m == nil || m[1] == token || LoadConfig().NodeAtlasToken != m[1] {
		t.Fatal("再次生成应覆盖旧 Token 并保存新值")
	}
	token = m[1]

	// 删除清空保存值
	rec = authed("POST", "/settings/telegram/nodeatlas-token/delete", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("删除应 303，得到 %d", rec.Code)
	}
	if LoadConfig().NodeAtlasToken != "" {
		t.Fatal("删除后生效 Token 应为空")
	}
	body = authed("GET", "/settings/telegram", nil).Body.String()
	if strings.Contains(body, token) || !strings.Contains(body, "Token 状态：未设置") {
		t.Fatal("删除后应显示未设置且不回显旧 Token")
	}
}

func TestNodeAtlasTokenEnvLocked(t *testing.T) {
	authed := naTokenAdmin(t)
	if err := SaveConfigUpdates(map[string]any{
		"NODEATLAS_INGEST_TOKEN": "backend-token",
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NODEATLAS_INGEST_TOKEN", "env-token")
	if !NodeAtlasTokenEnvLocked() || LoadConfig().NodeAtlasToken != "env-token" {
		t.Fatal("环境变量应锁定并覆盖后台保存值")
	}

	body := authed("GET", "/settings/telegram", nil).Body.String()
	for _, want := range []string{"env 锁定", "「生成 Token」不生效",
		"不会改变当前生效 Token",
		`formaction="/settings/telegram/nodeatlas-token/generate" formnovalidate disabled`} {
		if !strings.Contains(body, want) {
			t.Errorf("env 锁定时页面缺 %q", want)
		}
	}
	if strings.Contains(body, "env-token") || strings.Contains(body, "backend-token") {
		t.Fatal("env 锁定时也不应回显任何 Token 明文")
	}

	// env 锁定时生成被拒，不覆盖后台保存值
	rec := authed("POST", "/settings/telegram/nodeatlas-token/generate", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("env 锁定生成应 303 拒绝，得到 %d", rec.Code)
	}
	if loc, _ := url.QueryUnescape(rec.Header().Get("Location")); !strings.Contains(loc, "env 锁定") {
		t.Fatalf("env 锁定生成应提示 env 锁定，Location=%q", loc)
	}
	if saved := savedNodeAtlasToken(t); saved != "backend-token" {
		t.Fatal("env 锁定生成不应覆盖后台保存值")
	}

	// env 锁定时删除只清后台保存值，当前生效值不变并提示不生效
	rec = authed("POST", "/settings/telegram/nodeatlas-token/delete", nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("env 锁定删除应 303，得到 %d", rec.Code)
	}
	if loc, _ := url.QueryUnescape(rec.Header().Get("Location")); !strings.Contains(loc, "不生效") {
		t.Fatalf("env 锁定删除应提示对当前生效值不生效，Location=%q", loc)
	}
	if saved := savedNodeAtlasToken(t); saved != "" {
		t.Fatal("env 锁定删除应清空后台保存值")
	}
	if LoadConfig().NodeAtlasToken != "env-token" {
		t.Fatal("env 锁定删除不应改变当前生效 Token")
	}
	// 移除环境变量后旧保存值不应复活
	_ = os.Unsetenv("NODEATLAS_INGEST_TOKEN")
	if LoadConfig().NodeAtlasToken != "" {
		t.Fatal("移除环境变量后已删除的保存值不应复活")
	}
}

// savedNodeAtlasToken 读 config.json 里保存的 Token（不经 env 覆盖）。
func savedNodeAtlasToken(t *testing.T) string {
	t.Helper()
	raw, ok := readConfigFile()["NODEATLAS_INGEST_TOKEN"]
	if !ok {
		return ""
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
