package bot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBuildNodeAtlasPayloadMapping(t *testing.T) {
	post := Post{
		ID: "900001", Title: "ExampleHost | 2GB KVM $12/year in Frankfurt",
		URL: "https://lowendtalk.com/discussion/900001/x", Author: "ExampleHost",
		PostedAt: time.Date(2026, 12, 30, 6, 0, 0, 0, time.UTC),
	}
	info := &OfferInfo{
		IsOffer: true, Merchant: "ExampleHost", CPU: "2 vCore AMD EPYC",
		RAM: "2 GB", Disk: "40 GB NVMe", Network: "2 Gbps 不限流量",
		Virt: "KVM", Location: "法兰克福", Price: "$12.99/年",
		Coupon: "LET2026", OrderURL: "https://examplehost.test/cart.php?a=add&pid=12",
		Source: "ai",
	}
	detail := &Detail{Text: "2 vCPU / 2GB RAM / 40GB NVMe in Frankfurt. $12/year.",
		PostedAt: post.PostedAt}
	p := buildNodeAtlasPayload(post, info, detail)
	want := NodeAtlasPayload{
		SourceID: "900001", Title: post.Title, Merchant: "ExampleHost",
		ProductName: "2 vCore AMD EPYC / 2 GB / 40 GB NVMe",
		CPU:         "2 vCore AMD EPYC", Memory: "2 GB", Disk: "40 GB NVMe",
		Bandwidth: "2 Gbps", Traffic: "不限流量", Location: "法兰克福",
		Price: "12.99", PricePeriod: "year", Currency: "USD",
		Coupon: "LET2026", BuyURL: "https://examplehost.test/cart.php?a=add&pid=12",
		SourceURL: post.URL, Virtualization: "KVM",
		RawText: detail.Text, PublishedAt: "2026-12-30T06:00:00Z",
	}
	if p != want {
		t.Fatalf("payload 映射错误:\n got %+v\nwant %+v", p, want)
	}
	// JSON 字段名与约定一致
	raw, _ := json.Marshal(p)
	for _, key := range []string{
		`"source_id"`, `"title"`, `"merchant"`, `"product_name"`, `"cpu"`,
		`"memory"`, `"disk"`, `"bandwidth"`, `"traffic"`, `"location"`,
		`"price"`, `"price_period"`, `"currency"`, `"coupon"`, `"buy_url"`,
		`"source_url"`, `"virtualization"`, `"raw_text"`, `"published_at"`,
	} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("payload JSON 缺字段 %s: %s", key, raw)
		}
	}
}

func TestParsePriceAndSplitNetwork(t *testing.T) {
	prices := []struct{ in, amount, period, currency string }{
		{"$12/year", "12", "year", "USD"},
		{"$4.99/mo", "4.99", "month", "USD"},
		{"$4.99/月", "4.99", "month", "USD"},
		{"€10/year", "10", "year", "EUR"},
		{"10€/month", "10", "month", "EUR"},
		{"USD 12/month", "12", "month", "USD"},
		{"£9.99 per quarter", "9.99", "quarter", "GBP"},
		{"$12.00/年（首年）", "12", "year", "USD"},
		{"免费", "", "", ""},
		{"", "", "", ""},
	}
	for _, c := range prices {
		amount, period, currency := parsePrice(c.in)
		if amount != c.amount || period != c.period || currency != c.currency {
			t.Errorf("parsePrice(%q) = %q/%q/%q，期望 %q/%q/%q",
				c.in, amount, period, currency, c.amount, c.period, c.currency)
		}
	}
	networks := []struct{ in, bandwidth, traffic string }{
		{"2 Gbps 不限流量", "2 Gbps", "不限流量"},
		{"1 Gbps · 5 TB 流量", "1 Gbps", "5 TB"},
		{"500 Mbps / 2TB traffic", "500 Mbps", "2 TB"},
		{"不限流量", "", "不限流量"},
		{"10 Gbps", "10 Gbps", ""},
		{"", "", ""},
	}
	for _, c := range networks {
		bw, tr := splitNetwork(c.in)
		if bw != c.bandwidth || tr != c.traffic {
			t.Errorf("splitNetwork(%q) = %q/%q，期望 %q/%q", c.in, bw, tr, c.bandwidth, c.traffic)
		}
	}
}

// naTestServer 记录收到的 ingest 请求，failFirst 次先返回 500。
type naTestServer struct {
	*httptest.Server
	calls    atomic.Int32
	mu       sync.Mutex
	payloads []NodeAtlasPayload
	tokens   []string
	paths    []string
}

func newNATestServer(t *testing.T, failFirst int32) *naTestServer {
	t.Helper()
	s := &naTestServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := s.calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		var p NodeAtlasPayload
		_ = json.Unmarshal(body, &p)
		s.mu.Lock()
		s.payloads = append(s.payloads, p)
		s.tokens = append(s.tokens, r.Header.Get("X-Ingest-Token"))
		s.paths = append(s.paths, r.URL.Path)
		s.mu.Unlock()
		if n <= failFirst {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(s.Close)
	return s
}

func naTestCfg(serverURL string) *Config {
	cfg := defaultConfig()
	cfg.NodeAtlasURL = serverURL
	cfg.NodeAtlasToken = "test-ingest-token"
	return cfg
}

func TestDeliverNodeAtlasRetryAndDedupe(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	oldDelays := nodeAtlasRetryDelays
	nodeAtlasRetryDelays = []time.Duration{time.Millisecond, time.Millisecond}
	defer func() { nodeAtlasRetryDelays = oldDelays }()

	server := newNATestServer(t, 2) // 前两次 500，第三次成功
	cfg := naTestCfg(server.URL)
	state := LoadState()
	payload := NodeAtlasPayload{SourceID: "123", Title: "t", Price: "12"}

	if !deliverNodeAtlas(context.Background(), cfg, state, payload) {
		t.Fatal("重试后应推送成功")
	}
	if server.calls.Load() != 3 {
		t.Fatalf("应请求 3 次（2 失败+1 成功），得到 %d", server.calls.Load())
	}
	if server.paths[0] != "/api/ingest/let" || server.tokens[0] != "test-ingest-token" {
		t.Fatalf("路径/Token header 错误: %s %q", server.paths[0], server.tokens[0])
	}
	if state.NodeAtlasHashOf("123") == "" || len(state.NodeAtlasPendingList()) != 0 {
		t.Fatal("成功后应记已推哈希且队列为空")
	}
	// 同内容再推：去重跳过，不发请求（重载后仍去重，持久化）
	state = LoadState()
	if deliverNodeAtlas(context.Background(), cfg, state, payload) {
		t.Fatal("同内容重复推送应被去重跳过")
	}
	if server.calls.Load() != 3 {
		t.Fatalf("去重后不应再发请求，calls=%d", server.calls.Load())
	}
	// 内容变化（回帖更新）：同 source_id 再推
	payload.Price = "10"
	payload.Coupon = "NEWCODE"
	if !deliverNodeAtlas(context.Background(), cfg, state, payload) {
		t.Fatal("内容变化应同 source_id 更新推送")
	}
	if server.calls.Load() != 4 || server.payloads[3].Coupon != "NEWCODE" {
		t.Fatalf("更新推送错误: calls=%d payload=%+v", server.calls.Load(), server.payloads[3])
	}
}

func TestDeliverNodeAtlasQueueAndFlush(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	server := newNATestServer(t, 0)
	state := LoadState()
	payload := NodeAtlasPayload{SourceID: "456", Title: "queued"}

	// 未配置 Token：入队不发请求
	cfg := naTestCfg(server.URL)
	cfg.NodeAtlasToken = ""
	if deliverNodeAtlas(context.Background(), cfg, state, payload) {
		t.Fatal("未配置 Token 不应推送成功")
	}
	if server.calls.Load() != 0 || len(state.NodeAtlasPendingList()) != 1 {
		t.Fatalf("应入待推队列且未发请求: calls=%d pending=%d",
			server.calls.Load(), len(state.NodeAtlasPendingList()))
	}
	// 队列持久化：重载后仍在；未配置时 flush 不动队列
	state = LoadState()
	if n := flushNodeAtlasPending(context.Background(), cfg, state); n != 0 ||
		len(state.NodeAtlasPendingList()) != 1 {
		t.Fatalf("未配置时 flush 应保留队列: n=%d pending=%d", n, len(state.NodeAtlasPendingList()))
	}
	// 配置好 Token 后补推成功，队列清空
	cfg.NodeAtlasToken = "test-ingest-token"
	if n := flushNodeAtlasPending(context.Background(), cfg, state); n != 1 {
		t.Fatalf("配置后应补推 1 条，得到 %d", n)
	}
	if server.calls.Load() != 1 || len(state.NodeAtlasPendingList()) != 0 ||
		state.NodeAtlasHashOf("456") == "" {
		t.Fatalf("补推后状态错误: calls=%d pending=%d hash=%q",
			server.calls.Load(), len(state.NodeAtlasPendingList()), state.NodeAtlasHashOf("456"))
	}

	// 开关关：不推不入队
	cfg.NodeAtlasEnabled = false
	if deliverNodeAtlas(context.Background(), cfg, state,
		NodeAtlasPayload{SourceID: "789", Title: "off"}) {
		t.Fatal("开关关不应推送")
	}
	if server.calls.Load() != 1 || len(state.NodeAtlasPendingList()) != 0 {
		t.Fatal("开关关不应发请求或入队")
	}
}

func TestDeliverNodeAtlasFailureQueues(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	oldDelays := nodeAtlasRetryDelays
	nodeAtlasRetryDelays = []time.Duration{time.Millisecond}
	defer func() { nodeAtlasRetryDelays = oldDelays }()

	server := newNATestServer(t, 100) // 一直 500
	cfg := naTestCfg(server.URL)
	state := LoadState()
	payload := NodeAtlasPayload{SourceID: "999", Title: "fail"}
	if deliverNodeAtlas(context.Background(), cfg, state, payload) {
		t.Fatal("持续失败不应返回成功")
	}
	if server.calls.Load() != 2 {
		t.Fatalf("应即时重试 1 次共 2 请求，得到 %d", server.calls.Load())
	}
	pending := state.NodeAtlasPendingList()
	if len(pending) != 1 || !strings.Contains(pending[0].LastError, "500") {
		t.Fatalf("失败应入队并记错误: %+v", pending)
	}
	// flush 仍失败：尝试次数累加，队列保留
	if n := flushNodeAtlasPending(context.Background(), cfg, state); n != 0 {
		t.Fatalf("flush 失败应返回 0，得到 %d", n)
	}
	if got := state.NodeAtlasPendingList()[0].Attempts; got != 1 {
		t.Fatalf("补推尝试次数应为 1，得到 %d", got)
	}
}

func TestNodeAtlasConfigEnvOverrideAndSecret(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	// 默认：开 + 同机地址
	cfg := LoadConfig()
	if !cfg.NodeAtlasEnabled || cfg.NodeAtlasURL != "http://127.0.0.1:9999" {
		t.Fatalf("默认配置错误: enabled=%v url=%q", cfg.NodeAtlasEnabled, cfg.NodeAtlasURL)
	}
	// 后台保存值
	if err := SaveConfigUpdates(map[string]any{
		"NODEATLAS_URL":          "http://backend.example:9999",
		"NODEATLAS_INGEST_TOKEN": "backend-token",
	}); err != nil {
		t.Fatal(err)
	}
	cfg = LoadConfig()
	if cfg.NodeAtlasURL != "http://backend.example:9999" || cfg.NodeAtlasToken != "backend-token" {
		t.Fatalf("后台保存值未生效: %q %q", cfg.NodeAtlasURL, cfg.NodeAtlasToken)
	}
	// 环境变量覆盖后台保存值
	t.Setenv("NODEATLAS_URL", "http://env.example:9999")
	t.Setenv("NODEATLAS_INGEST_TOKEN", "env-token")
	cfg = LoadConfig()
	if cfg.NodeAtlasURL != "http://env.example:9999" || cfg.NodeAtlasToken != "env-token" {
		t.Fatalf("环境变量应覆盖后台值: %q %q", cfg.NodeAtlasURL, cfg.NodeAtlasToken)
	}
	// Token 在后台字段中不回显明文，只标已设置
	for _, f := range cfg.EditableFields() {
		if f.Key == "NODEATLAS_INGEST_TOKEN" {
			if !f.Secret || f.Value != "" || !f.IsSet {
				t.Fatalf("Token 字段应 secret 不回显且 IsSet: %+v", f)
			}
		}
	}
}

func TestNodeAtlasAdminSettings(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("ADMIN_USERNAME", "admin")
	t.Setenv("ADMIN_PASSWORD", "secret-pass")
	handler := NewAdminHandler()
	form := url.Values{"username": {"admin"}, "password": {"secret-pass"}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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
	body := authed("GET", "/settings/telegram", nil).Body.String()
	for _, want := range []string{"NodeAtlas 推送", "NODEATLAS_ENABLED",
		"NODEATLAS_URL", "NODEATLAS_INGEST_TOKEN", "http://127.0.0.1:9999"} {
		if !strings.Contains(body, want) {
			t.Errorf("Telegram 设置页缺 %q", want)
		}
	}
	// 保存 NodeAtlas 设置（scope 含两组，模拟页面表单）
	rec = authed("POST", "/settings/telegram", url.Values{
		"_scope":                 {"Telegram 推送,NodeAtlas 推送"},
		"NODEATLAS_ENABLED":      {"on"},
		"NODEATLAS_URL":          {"http://172.17.0.1:9999"},
		"NODEATLAS_INGEST_TOKEN": {"saved-na-token"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("保存应 303，得到 %d", rec.Code)
	}
	cfg := LoadConfig()
	if !cfg.NodeAtlasEnabled || cfg.NodeAtlasURL != "http://172.17.0.1:9999" ||
		cfg.NodeAtlasToken != "saved-na-token" {
		t.Fatalf("保存后配置错误: enabled=%v url=%q token=%q",
			cfg.NodeAtlasEnabled, cfg.NodeAtlasURL, cfg.NodeAtlasToken)
	}
	// 页面不回显 Token 明文
	body = authed("GET", "/settings/telegram", nil).Body.String()
	if strings.Contains(body, "saved-na-token") {
		t.Fatal("设置页不应回显 Token 明文")
	}
	if !strings.Contains(body, "已设置，留空不修改") {
		t.Fatal("Token 已设置时应显示占位提示")
	}
}

// TestScanOncePushesTelegramAndNodeAtlas 引擎集成：TG 与 NA 各推一份，
// 第二轮全部去重不重复推。
func TestScanOncePushesTelegramAndNodeAtlas(t *testing.T) {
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
	server := newNATestServer(t, 0)
	cfg := testCfg()
	cfg.NodeAtlasURL = server.URL
	cfg.NodeAtlasToken = "test-ingest-token"
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	result, err := ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 2 || telegramCalls.Load() != 2 {
		t.Fatalf("TG 应推 2 条: %+v telegram=%d", result, telegramCalls.Load())
	}
	if result.NodeAtlasPushed != 2 || server.calls.Load() != 2 {
		t.Fatalf("NodeAtlas 应推 2 条: %+v na=%d", result, server.calls.Load())
	}
	ids := map[string]bool{}
	for _, p := range server.payloads {
		ids[p.SourceID] = true
		if p.SourceURL == "" || p.Title == "" {
			t.Errorf("payload 缺 source_url/title: %+v", p)
		}
	}
	if !ids["900001"] || !ids["900002"] {
		t.Fatalf("NA source_id 应为帖子 ID: %v", ids)
	}
	// 第二轮：TG 与 NA 都去重
	result, err = ScanOnce(context.Background(), cfg, state, em, ScanOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if result.Pushed != 0 || telegramCalls.Load() != 2 || server.calls.Load() != 2 {
		t.Fatalf("第二轮不应重复推送: %+v telegram=%d na=%d",
			result, telegramCalls.Load(), server.calls.Load())
	}
}

// TestCheckRepliesPushesNodeAtlasUpdate 回帖补推同步推 NA 更新（同 source_id）。
func TestCheckRepliesPushesNodeAtlasUpdate(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	var telegramCalls atomic.Int32
	var attempts []string
	factory := mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Host, "api.telegram.org"):
				telegramCalls.Add(1)
				return textResponse(200, `{"ok":true}`), nil
			case strings.Contains(r.URL.Path, "/discussion/"):
				return textResponse(200, replyDetailHTML), nil
			}
			return textResponse(404, "not found"), nil
		},
	}, &attempts)
	server := newNATestServer(t, 0)
	cfg := testCfg()
	cfg.NodeAtlasURL = server.URL
	cfg.NodeAtlasToken = "test-ingest-token"
	state := LoadState()
	post := Post{ID: "123", Title: "GreenCloud Black Friday",
		URL: "https://lowendtalk.com/discussion/123/greencloud", Author: "GreenCloud",
		PostedAt: time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)}
	state.MarkPushedMeta(post.ID, post.Title, post.URL, "", "h", time.Time{})
	state.UpdateReplyBaseline(post.ID, "1001", "GreenCloud")
	// 推送时间设在回复之前（MarkPushedMeta 用真实当前时间）
	state.mu.Lock()
	record := state.data.Pushed[post.ID]
	record.PushedAt = "2026-12-30T10:30:00Z"
	state.data.Pushed[post.ID] = record
	state.saveLocked()
	state.mu.Unlock()

	detail, err := ParseDetailAt([]byte(replyDetailHTML), post.URL, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	detail.PostedAt = post.PostedAt
	em := &ExitManager{Cfg: cfg, State: state, Factory: factory}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	n, err := checkReplies(context.Background(), cfg, state, em, post, detail, ScanOptions{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || telegramCalls.Load() != 1 {
		t.Fatalf("回帖应补推 TG 1 条: n=%d telegram=%d", n, telegramCalls.Load())
	}
	if server.calls.Load() != 1 {
		t.Fatalf("回帖更新应推 NA 1 条，得到 %d", server.calls.Load())
	}
	p := server.payloads[0]
	if p.SourceID != "123" || p.Price != "24" || p.PricePeriod != "year" ||
		p.Currency != "USD" || p.Coupon != "GCFLASH" {
		t.Fatalf("回帖 NA payload 错误: %+v", p)
	}
	if p.PublishedAt != "2026-12-30T09:00:00Z" {
		t.Fatalf("回帖更新 published_at 应保留首帖时间，得到 %q", p.PublishedAt)
	}
}
