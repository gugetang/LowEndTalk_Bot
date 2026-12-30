package bot

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestValidateProxyURL(t *testing.T) {
	valid := []string{
		"http://127.0.0.1:8080",
		"https://user:pass@proxy.example.com:8443",
		"socks5://user:pass@10.0.0.1:1080",
		"socks5h://host.example.com:1080",
		"socks5://host.example.com",
	}
	for _, raw := range valid {
		if _, err := ValidateProxyURL(raw); err != nil {
			t.Errorf("应通过校验 %q: %v", raw, err)
		}
	}
	invalid := []string{
		"",
		"ftp://host:21",
		"http://",
		"socks5://host:99999",
		"http://host:8080/some/path",
		"http://host:8080/?x=1",
		"not a url",
		"host:1080",
	}
	for _, raw := range invalid {
		if _, err := ValidateProxyURL(raw); err == nil {
			t.Errorf("应拒绝 %q", raw)
		}
	}
	if got := MaskProxyURL("socks5://user:secret@host:1080"); strings.Contains(got, "secret") {
		t.Errorf("掩码后仍含密码: %s", got)
	}
}

func TestIsBlockedResponse(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   bool
	}{
		{403, "<title>Just a moment...</title> challenge", true},
		{503, "Attention Required! | Cloudflare", true},
		{403, "cf-ray: abc123", true},
		{403, "Forbidden by server config", false},
		{200, "challenge", false},
		{404, "challenge", false},
	}
	for _, c := range cases {
		if got := IsBlockedResponse(c.status, []byte(c.body)); got != c.want {
			t.Errorf("status=%d body=%q: got %v want %v", c.status, c.body, got, c.want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func textResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

// mockFactory 按代理 URL 返回不同的 mock transport，记录尝试顺序。
func mockFactory(handlers map[string]roundTripFunc, attempts *[]string) TransportFactory {
	var mu sync.Mutex // 详情并发抓取时保护 attempts
	return func(proxyURL string) (http.RoundTripper, error) {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			*attempts = append(*attempts, proxyURL)
			mu.Unlock()
			handler, ok := handlers[proxyURL]
			if !ok {
				return nil, errors.New("no mock for " + proxyURL)
			}
			return handler(r)
		}), nil
	}
}

func testState(t *testing.T) *State {
	t.Helper()
	t.Setenv("DATA_DIR", t.TempDir())
	return LoadState()
}

func TestFetchDirectFirstSwitchesOnBlocked(t *testing.T) {
	state := testState(t)
	cfg := defaultConfig()
	cfg.Exits = []Exit{
		{ID: "exit-1", URL: "socks5://a.test:1080", Enabled: true},
		{ID: "exit-2", URL: "http://b.test:8080", Enabled: true},
	}
	var attempts []string
	em := &ExitManager{Cfg: cfg, State: state, Factory: mockFactory(map[string]roundTripFunc{
		"": func(r *http.Request) (*http.Response, error) {
			return textResponse(403, "Just a moment... challenge"), nil
		},
		"socks5://a.test:1080": func(r *http.Request) (*http.Response, error) { return nil, errors.New("connection refused") },
		"http://b.test:8080":   func(r *http.Request) (*http.Response, error) { return textResponse(200, "offers page"), nil },
	}, &attempts)}

	result, err := em.Fetch(context.Background(), "https://lowendtalk.com/categories/offers")
	if err != nil {
		t.Fatalf("Fetch 失败: %v", err)
	}
	if string(result.Body) != "offers page" || result.Candidate.Exit == nil || result.Candidate.Exit.ID != "exit-2" {
		t.Errorf("应切换到 exit-2 成功，得到 %+v", result.Candidate)
	}
	want := []string{"", "socks5://a.test:1080", "http://b.test:8080"}
	if strings.Join(attempts, ",") != strings.Join(want, ",") {
		t.Errorf("尝试顺序 %v，期望 %v", attempts, want)
	}
}

func TestFetchAllBlocked(t *testing.T) {
	state := testState(t)
	cfg := defaultConfig()
	cfg.Exits = []Exit{{ID: "exit-1", URL: "socks5://a.test:1080", Enabled: true}}
	var attempts []string
	blocked := func(r *http.Request) (*http.Response, error) {
		return textResponse(503, "Attention Required"), nil
	}
	em := &ExitManager{Cfg: cfg, State: state, Factory: mockFactory(map[string]roundTripFunc{
		"": blocked, "socks5://a.test:1080": blocked,
	}, &attempts)}
	_, err := em.Fetch(context.Background(), "https://lowendtalk.com/categories/offers")
	var allErr *AllExitsError
	if !errors.As(err, &allErr) || !allErr.Blocked {
		t.Fatalf("应返回 Blocked 的 AllExitsError，得到 %v", err)
	}
}

func TestProxyRotationAndUnhealthySkip(t *testing.T) {
	state := testState(t)
	cfg := defaultConfig()
	cfg.Exits = []Exit{
		{ID: "exit-1", URL: "socks5://a.test:1080", Enabled: true},
		{ID: "exit-2", URL: "socks5://b.test:1080", Enabled: true},
		{ID: "exit-3", URL: "socks5://c.test:1080", Enabled: false}, // 禁用
	}
	em := &ExitManager{Cfg: cfg, State: state}
	// 直连优先，代理间轮换起始位置
	first := em.Candidates()
	second := em.Candidates()
	if first[0].ProxyURL != "" || first[1].Exit.ID != "exit-1" || second[1].Exit.ID != "exit-2" {
		t.Errorf("候选顺序错误: %+v -> %+v", first, second)
	}
	if len(first) != 3 {
		t.Errorf("禁用出口不应出现，候选数 %d", len(first))
	}
	// 标记 exit-1 失效后应被跳过
	state.SetHealth("exit-1", &HealthResult{OK: false, Error: "down"})
	cands := em.Candidates()
	if len(cands) != 2 || cands[1].Exit.ID != "exit-2" {
		t.Errorf("失效出口应跳过，得到 %+v", cands)
	}
}

func TestProxyOffDirectOnly(t *testing.T) {
	state := testState(t)
	cfg := defaultConfig()
	off := false
	cfg.ProxyEnabled = &off
	cfg.Exits = []Exit{{ID: "exit-1", URL: "socks5://a.test:1080", Enabled: true}}
	em := &ExitManager{Cfg: cfg, State: state}
	if cands := em.Candidates(); len(cands) != 1 || cands[0].ProxyURL != "" {
		t.Errorf("代理关时应全部直连，得到 %+v", cands)
	}
	if c := em.ProxyCandidates("pinned", "exit-1"); len(c) != 1 || c[0].ProxyURL != "" {
		t.Errorf("代理关时 pinned 也应直连: %+v", c)
	}
	if c := em.ProxyCandidates("follow", ""); len(c) != 1 || c[0].ProxyURL != "" {
		t.Errorf("代理关时 follow 应直连: %+v", c)
	}
	// 未设置开关：有启用出口默认开，无出口默认关
	cfg.ProxyEnabled = nil
	if !cfg.ProxyOn() {
		t.Error("有启用出口时代理应默认开")
	}
	cfg.Exits = nil
	if cfg.ProxyOn() {
		t.Error("无出口时代理应默认关")
	}
}

func TestProxyCandidatesModes(t *testing.T) {
	state := testState(t)
	cfg := defaultConfig()
	cfg.Exits = []Exit{{ID: "exit-1", URL: "socks5://a.test:1080", Enabled: true}}
	em := &ExitManager{Cfg: cfg, State: state}
	if c := em.ProxyCandidates("direct", ""); len(c) != 1 || c[0].ProxyURL != "" {
		t.Errorf("direct 模式应直连: %+v", c)
	}
	if c := em.ProxyCandidates("pinned", "exit-1"); len(c) != 1 || c[0].ProxyURL == "" {
		t.Errorf("pinned 模式应使用指定出口: %+v", c)
	}
	if c := em.ProxyCandidates("follow", ""); len(c) != 2 {
		t.Errorf("follow 模式应跟随扫描出口（直连+出口）: %+v", c)
	}
}

func TestCheckExitHealth(t *testing.T) {
	state := testState(t)
	cfg := defaultConfig()
	var attempts []string
	em := &ExitManager{Cfg: cfg, State: state, Factory: mockFactory(map[string]roundTripFunc{
		"socks5://a.test:1080": func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "ipify") {
				return textResponse(200, `{"ip":"203.0.113.7"}`), nil
			}
			return textResponse(200, "<html>LowEndTalk</html>"), nil
		},
		"socks5://b.test:1080": func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "ipify") {
				return textResponse(200, `{"ip":"203.0.113.8"}`), nil
			}
			return textResponse(403, "cf challenge"), nil
		},
	}, &attempts)}

	ok := em.CheckExitHealth(context.Background(), Exit{ID: "exit-1", URL: "socks5://a.test:1080", Enabled: true})
	if !ok.OK || ok.IP != "203.0.113.7" || !ok.LETOK {
		t.Errorf("健康出口检测错误: %+v", ok)
	}
	blocked := em.CheckExitHealth(context.Background(), Exit{ID: "exit-2", URL: "socks5://b.test:1080", Enabled: true})
	if blocked.OK || blocked.LETOK || blocked.IP != "203.0.113.8" {
		t.Errorf("被拦截出口应标记失效但保留 IP: %+v", blocked)
	}
}
