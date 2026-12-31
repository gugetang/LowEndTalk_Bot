package bot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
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
		Source: "LowEndTalk", SourceID: "900001", Title: post.Title, Merchant: "ExampleHost",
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

func TestRecordOfferFeedAndAPI(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	cfg := defaultConfig()
	cfg.NodeAtlasToken = "test-token"
	state := LoadState()
	payload := NodeAtlasPayload{SourceID: "123", Title: "t", Price: "12"}
	if !recordNodeAtlasOffer(cfg, state, payload) {
		t.Fatal("应记入 feed")
	}
	// 同内容重复：去重（重载后仍去重）
	state = LoadState()
	if recordNodeAtlasOffer(cfg, state, payload) {
		t.Fatal("同内容应去重")
	}
	// 内容变化：更新并分配新 seq
	payload.Price = "10"
	if !recordNodeAtlasOffer(cfg, state, payload) {
		t.Fatal("内容变化应更新 feed")
	}
	records, maxSeq := state.OffersSince(0, 100)
	if len(records) != 1 || records[0].Payload.Price != "10" || maxSeq != 2 {
		t.Fatalf("feed 错误: %+v maxSeq=%d", records, maxSeq)
	}
	if recs, _ := state.OffersSince(2, 100); len(recs) != 0 {
		t.Fatalf("since=2 应无新条目: %+v", recs)
	}
	// API 鉴权与拉取
	if err := SaveConfigUpdates(map[string]any{"NODEATLAS_INGEST_TOKEN": "test-token", "NODEATLAS_ENABLED": true}); err != nil {
		t.Fatal(err)
	}
	handler := NewAdminHandler()
	get := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/api/offers?since=0", nil)
		if token != "" {
			req.Header.Set("X-Ingest-Token", token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("错 token 应 401，得到 %d", rec.Code)
	}
	rec := get("test-token")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"source_id":"123"`) ||
		!strings.Contains(rec.Body.String(), `"next_cursor":2`) {
		t.Fatalf("API 拉取错误: %d %s", rec.Code, rec.Body.String())
	}
	// 开关关：API 拒绝，且不再记录
	cfg.NodeAtlasEnabled = false
	if recordNodeAtlasOffer(cfg, state, NodeAtlasPayload{SourceID: "789", Title: "off"}) {
		t.Fatal("开关关不应记录")
	}
	if err := SaveConfigUpdates(map[string]any{"NODEATLAS_ENABLED": false}); err != nil {
		t.Fatal(err)
	}
	if rec := get("test-token"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("开关关 API 应 401，得到 %d", rec.Code)
	}
}

func TestNodeAtlasConfigEnvOverrideAndSecret(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	// 默认：API 开
	cfg := LoadConfig()
	if !cfg.NodeAtlasEnabled {
		t.Fatalf("默认配置错误: enabled=%v", cfg.NodeAtlasEnabled)
	}
	// 后台保存值
	if err := SaveConfigUpdates(map[string]any{
		"NODEATLAS_INGEST_TOKEN": "backend-token",
	}); err != nil {
		t.Fatal(err)
	}
	cfg = LoadConfig()
	if cfg.NodeAtlasToken != "backend-token" {
		t.Fatalf("后台保存值未生效: %q", cfg.NodeAtlasToken)
	}
	// 环境变量覆盖后台保存值
	t.Setenv("NODEATLAS_INGEST_TOKEN", "env-token")
	cfg = LoadConfig()
	if cfg.NodeAtlasToken != "env-token" {
		t.Fatalf("环境变量应覆盖后台值: %q", cfg.NodeAtlasToken)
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
	for _, want := range []string{"Token设置", "NODEATLAS_ENABLED",
		"NODEATLAS_INGEST_TOKEN", "/api/offers", "添加 Token", "删除 Token"} {
		if !strings.Contains(body, want) {
			t.Errorf("Telegram 设置页缺 %q", want)
		}
	}
	// 保存 NodeAtlas 设置（scope 含两组，模拟页面表单）
	rec = authed("POST", "/settings/telegram", url.Values{
		"_scope":                 {"Telegram 推送,Token设置"},
		"NODEATLAS_ENABLED":      {"on"},
		"NODEATLAS_INGEST_TOKEN": {"saved-na-token"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("保存应 303，得到 %d", rec.Code)
	}
	cfg := LoadConfig()
	if !cfg.NodeAtlasEnabled || cfg.NodeAtlasToken != "saved-na-token" {
		t.Fatalf("保存后配置错误: enabled=%v token=%q", cfg.NodeAtlasEnabled, cfg.NodeAtlasToken)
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

// TestScanOncePushesTelegramAndNodeAtlas 引擎集成：TG 推一份、优惠记入 API feed，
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
	cfg := testCfg()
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
	if result.NodeAtlasPushed != 2 {
		t.Fatalf("优惠 API 应记 2 条: %+v", result)
	}
	ids := map[string]bool{}
	records, _ := state.OffersSince(0, 100)
	for _, rec := range records {
		p := rec.Payload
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
	if result.Pushed != 0 || telegramCalls.Load() != 2 || result.NodeAtlasPushed != 0 {
		t.Fatalf("第二轮不应重复推送: %+v telegram=%d", result, telegramCalls.Load())
	}
}

// TestCheckRepliesPushesNodeAtlasUpdate 回帖补推同步更新 feed（同 source_id）。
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
	cfg := testCfg()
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
	records, _ := state.OffersSince(0, 100)
	if len(records) != 1 {
		t.Fatalf("回帖更新应记入 feed 1 条，得到 %d", len(records))
	}
	p := records[0].Payload
	if p.SourceID != "123" || p.Price != "24" || p.PricePeriod != "year" ||
		p.Currency != "USD" || p.Coupon != "GCFLASH" {
		t.Fatalf("回帖 NA payload 错误: %+v", p)
	}
	if p.PublishedAt != "2026-12-30T09:00:00Z" {
		t.Fatalf("回帖更新 published_at 应保留首帖时间，得到 %q", p.PublishedAt)
	}
}

// 实时推送：接收方保持长连接，提取记入 feed 后立即收到推送，
// 不用定时拉取；无 token 拒绝。
func TestOffersStreamRealtimePush(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	if err := SaveConfigUpdates(map[string]any{"NODEATLAS_INGEST_TOKEN": "stream-token", "NODEATLAS_ENABLED": true}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(NewAdminHandler())
	defer srv.Close()

	// 无 token 拒绝
	resp, err := http.Get(srv.URL + "/api/offers/stream?since=0")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 token 应 401，得到 %d", resp.StatusCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/offers/stream?since=0", nil)
	req.Header.Set("X-Ingest-Token", "stream-token")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream 应 200，得到 %d", resp.StatusCode)
	}
	lines := make(chan string, 64)
	go func() {
		buf := make([]byte, 4096)
		var acc strings.Builder
		for {
			n, err := resp.Body.Read(buf)
			if n > 0 {
				acc.Write(buf[:n])
				for strings.Contains(acc.String(), "\n") {
					s := acc.String()
					i := strings.Index(s, "\n")
					lines <- s[:i]
					acc.Reset()
					acc.WriteString(s[i+1:])
				}
			}
			if err != nil {
				return
			}
		}
	}()
	// 等连接建立（: connected）后再提取，确保测的是实时推送而非补推
	deadline := time.After(3 * time.Second)
connected:
	for {
		select {
		case line := <-lines:
			if strings.Contains(line, "connected") {
				break connected
			}
		case <-deadline:
			t.Fatal("stream 未建立连接")
		}
	}
	cfg := LoadConfig()
	state := LoadState()
	if !recordNodeAtlasOffer(cfg, state, NodeAtlasPayload{SourceID: "555", Title: "Realtime Offer", Merchant: "ExampleHost"}) {
		t.Fatal("应记入 feed")
	}
	deadline = time.After(3 * time.Second)
	for {
		select {
		case line := <-lines:
			if strings.HasPrefix(line, "data:") && strings.Contains(line, `"source_id":"555"`) {
				return // 实时收到
			}
		case <-deadline:
			t.Fatal("提取后未实时收到推送")
		}
	}
}
