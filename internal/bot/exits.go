package bot

// 出口管理：代理 URL 校验、策略轮换、Cloudflare 拦截检测与自动切换、健康检测。
// HTTP/HTTPS 代理走 net/http Transport.Proxy，SOCKS5 走 golang.org/x/net/proxy。
// 作者：Alilang

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

var proxySchemes = map[string]bool{
	"http": true, "https": true, "socks5": true, "socks5h": true,
}

// ValidateProxyURL 校验并规范化代理 URL，支持 http/https/socks5/socks5h，可带账号密码。
func ValidateProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("代理 URL 不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("代理 URL 解析失败: %v", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if !proxySchemes[scheme] {
		return "", fmt.Errorf("不支持的代理协议 %q（仅 http/https/socks5/socks5h）", u.Scheme)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("代理 URL 缺少主机名")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("代理端口无效: %s", port)
		}
	}
	if u.Path != "" && u.Path != "/" {
		return "", fmt.Errorf("代理 URL 不应包含路径: %s", u.Path)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("代理 URL 不应包含查询参数或片段")
	}
	u.Scheme = scheme
	u.Path = ""
	return u.String(), nil
}

// MaskProxyURL 隐藏代理 URL 中的密码，用于页面展示。
func MaskProxyURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, hasPassword := u.User.Password(); hasPassword {
		return u.Scheme + "://" + u.User.Username() + ":***@" + u.Host
	}
	return raw
}

// IsBlockedResponse 判断是否为 Cloudflare 拦截响应：
// 403/503 且正文含 challenge / Attention Required / cf- 等特征。
func IsBlockedResponse(status int, body []byte) bool {
	if status != http.StatusForbidden && status != http.StatusServiceUnavailable {
		return false
	}
	text := strings.ToLower(string(body))
	for _, marker := range []string{"challenge", "attention required", "cf-", "just a moment"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// transportForProxy 按代理 URL 构建 http.Transport；空字符串表示直连。
func transportForProxy(proxyURL string) (http.RoundTripper, error) {
	base := &http.Transport{
		Proxy: nil, // 直连时明确不用环境变量代理
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          10,
		IdleConnTimeout:       60 * time.Second,
	}
	if proxyURL == "" {
		return base, nil
	}
	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		base.Proxy = http.ProxyURL(u)
		return base, nil
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			password, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: password}
		}
		dialer, err := proxy.SOCKS5("tcp", u.Host, auth, proxy.Direct)
		if err != nil {
			return nil, err
		}
		if cd, ok := dialer.(proxy.ContextDialer); ok {
			base.DialContext = cd.DialContext
		} else {
			base.DialContext = func(_ context.Context, network, addr string) (net.Conn, error) {
				return dialer.Dial(network, addr)
			}
		}
		return base, nil
	}
	return nil, fmt.Errorf("不支持的代理协议 %q", u.Scheme)
}

// Candidate 是一次请求可尝试的一条出口（Exit 为 nil 表示直连）。
type Candidate struct {
	Exit     *Exit
	ProxyURL string
	Label    string
}

// TransportFactory 按代理 URL 返回 RoundTripper，测试时注入 mock。
type TransportFactory func(proxyURL string) (http.RoundTripper, error)

// ExitManager 按策略给出出口候选并执行带切换的请求。
type ExitManager struct {
	Cfg     *Config
	State   *State
	Factory TransportFactory // nil 时用真实 transport
}

func (m *ExitManager) client(proxyURL string, timeout time.Duration) (*http.Client, error) {
	factory := m.Factory
	if factory == nil {
		factory = transportForProxy
	}
	tr, err := factory(proxyURL)
	if err != nil {
		return nil, err
	}
	return &http.Client{Transport: tr, Timeout: timeout}, nil
}

// usableExits 返回启用且未被标记失效的出口（健康检测失败的跳过）。
func (m *ExitManager) usableExits() []Exit {
	var out []Exit
	for _, e := range m.Cfg.Exits {
		if !e.Enabled {
			continue
		}
		if h := m.State.HealthOf(e.ID); h != nil && !h.OK {
			continue
		}
		out = append(out, e)
	}
	return out
}

func exitCandidate(e Exit) Candidate {
	label := e.ID
	if e.Note != "" {
		label = e.ID + "（" + e.Note + "）"
	}
	return Candidate{Exit: &e, ProxyURL: e.URL, Label: label}
}

var directCandidate = Candidate{Exit: nil, ProxyURL: "", Label: "直连"}

// Candidates 按 EXIT_STRATEGY 返回本次抓取的出口尝试顺序。
//   - direct_first：直连优先，失败依次切代理
//   - round_robin：启用出口间轮询（无可用出口时直连）
//   - pinned：只用指定出口（即使禁用/失效也用；找不到则无候选）
func (m *ExitManager) Candidates() []Candidate {
	switch m.Cfg.ExitStrategy {
	case "round_robin":
		exits := m.usableExits()
		if len(exits) == 0 {
			return []Candidate{directCandidate}
		}
		start := m.State.NextRR() % len(exits)
		var out []Candidate
		for i := 0; i < len(exits); i++ {
			out = append(out, exitCandidate(exits[(start+i)%len(exits)]))
		}
		return out
	case "pinned":
		if e := m.Cfg.FindExit(m.Cfg.ExitPinnedID); e != nil {
			return []Candidate{exitCandidate(*e)}
		}
		return nil
	default: // direct_first
		out := []Candidate{directCandidate}
		for _, e := range m.usableExits() {
			out = append(out, exitCandidate(e))
		}
		return out
	}
}

// ProxyCandidates 按 AI/TG 的出口方式返回候选：direct / follow（跟随出口策略）/ pinned。
func (m *ExitManager) ProxyCandidates(mode, pinnedID string) []Candidate {
	switch mode {
	case "follow":
		if cands := m.Candidates(); len(cands) > 0 {
			return cands
		}
		return []Candidate{directCandidate}
	case "pinned":
		if e := m.Cfg.FindExit(pinnedID); e != nil {
			return []Candidate{exitCandidate(*e)}
		}
		return []Candidate{directCandidate}
	default: // direct
		return []Candidate{directCandidate}
	}
}

// AllExitsError 表示全部出口都失败（被拦截或连接失败）。
type AllExitsError struct {
	Blocked bool // 至少一条出口收到 Cloudflare 拦截响应
	Errors  []string
}

func (e *AllExitsError) Error() string {
	return "全部出口失败: " + strings.Join(e.Errors, "; ")
}

// FetchResult 是一次成功抓取的结果。
type FetchResult struct {
	Status    int
	Body      []byte
	Candidate Candidate
}

const maxBodyBytes = 8 << 20

var browserHeaders = map[string]string{
	"User-Agent":      "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Accept":          "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
	"Accept-Language": "en-US,en;q=0.9",
}

// Fetch 按出口候选顺序抓取 URL：连接失败或被 Cloudflare 拦截时自动换下一条出口，
// 全部失败返回 *AllExitsError。非拦截的 HTTP 状态（如 404）直接返回。
func (m *ExitManager) Fetch(ctx context.Context, rawURL string) (*FetchResult, error) {
	cands := m.Candidates()
	if len(cands) == 0 {
		return nil, &AllExitsError{Errors: []string{"pinned 策略指定的出口不存在: " + m.Cfg.ExitPinnedID}}
	}
	timeout := time.Duration(m.Cfg.FetchTimeout) * time.Second
	allErr := &AllExitsError{}
	for _, cand := range cands {
		client, err := m.client(cand.ProxyURL, timeout)
		if err != nil {
			allErr.Errors = append(allErr.Errors, cand.Label+": "+err.Error())
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		for k, v := range browserHeaders {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			allErr.Errors = append(allErr.Errors, cand.Label+": 连接失败 "+trimErr(err))
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		resp.Body.Close()
		if IsBlockedResponse(resp.StatusCode, body) {
			allErr.Blocked = true
			allErr.Errors = append(allErr.Errors,
				fmt.Sprintf("%s: 被拦截 HTTP %d", cand.Label, resp.StatusCode))
			continue
		}
		return &FetchResult{Status: resp.StatusCode, Body: body, Candidate: cand}, nil
	}
	return nil, allErr
}

// DoWithCandidates 用候选出口依次执行请求（AI/TG 用）：仅连接失败时换下一条，
// 收到 HTTP 响应即返回（状态码由调用方判断）。makeReq 每次调用需返回新请求。
func (m *ExitManager) DoWithCandidates(
	cands []Candidate,
	timeout time.Duration,
	makeReq func() (*http.Request, error),
) (status int, body []byte, cand Candidate, err error) {
	var lastErr error
	for _, c := range cands {
		client, cerr := m.client(c.ProxyURL, timeout)
		if cerr != nil {
			lastErr = cerr
			continue
		}
		req, rerr := makeReq()
		if rerr != nil {
			return 0, nil, c, rerr
		}
		resp, derr := client.Do(req)
		if derr != nil {
			lastErr = derr
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		resp.Body.Close()
		return resp.StatusCode, data, c, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("无可用出口")
	}
	return 0, nil, Candidate{}, lastErr
}

func trimErr(err error) string {
	s := err.Error()
	if len(s) > 200 {
		s = s[:200] + "..."
	}
	return s
}

// CheckExitHealth 检测一条出口：经代理查出口 IP 与延迟，并请求 LET 首页判断能否打开。
func (m *ExitManager) CheckExitHealth(ctx context.Context, e Exit) *HealthResult {
	result := &HealthResult{CheckedAt: nowISO()}
	timeout := time.Duration(m.Cfg.ExitHealthTimeout) * time.Second
	client, err := m.client(e.URL, timeout)
	if err != nil {
		result.Error = err.Error()
		return result
	}

	// 1) 出口 IP + 延迟
	start := time.Now()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, m.Cfg.ExitIPCheckURL, nil)
	resp, err := client.Do(req)
	result.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		result.Error = "IP 查询失败: " + trimErr(err)
		return result
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	result.IP = parseIPResponse(body)
	if result.IP == "" {
		result.Error = fmt.Sprintf("IP 查询无结果 HTTP %d", resp.StatusCode)
		return result
	}

	// 2) LET 能否打开（非拦截且状态 < 400）
	req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, m.Cfg.ExitLETCheckURL, nil)
	for k, v := range browserHeaders {
		req2.Header.Set(k, v)
	}
	resp2, err := client.Do(req2)
	if err != nil {
		result.Error = "LET 请求失败: " + trimErr(err)
		return result
	}
	body2, _ := io.ReadAll(io.LimitReader(resp2.Body, maxBodyBytes))
	resp2.Body.Close()
	result.LETStatus = resp2.StatusCode
	if IsBlockedResponse(resp2.StatusCode, body2) {
		result.Error = fmt.Sprintf("LET 被 Cloudflare 拦截 HTTP %d", resp2.StatusCode)
		return result
	}
	result.LETOK = resp2.StatusCode < 400
	if !result.LETOK {
		result.Error = fmt.Sprintf("LET 返回 HTTP %d", resp2.StatusCode)
		return result
	}
	result.OK = true
	return result
}

// parseIPResponse 解析 IP 查询接口响应，兼容 {"ip":"1.2.3.4"} 与纯文本。
func parseIPResponse(body []byte) string {
	var payload struct {
		IP string `json:"ip"`
	}
	if json.Unmarshal(body, &payload) == nil && payload.IP != "" {
		return payload.IP
	}
	text := strings.TrimSpace(string(body))
	if net.ParseIP(text) != nil {
		return text
	}
	return ""
}

// CheckAllHealth 并行检测全部出口并保存结果，返回 exitID -> 结果。
func (m *ExitManager) CheckAllHealth(ctx context.Context) map[string]*HealthResult {
	results := make(map[string]*HealthResult, len(m.Cfg.Exits))
	type item struct {
		id string
		r  *HealthResult
	}
	ch := make(chan item, len(m.Cfg.Exits))
	for _, e := range m.Cfg.Exits {
		go func(e Exit) { ch <- item{e.ID, m.CheckExitHealth(ctx, e)} }(e)
	}
	for range m.Cfg.Exits {
		it := <-ch
		results[it.id] = it.r
		m.State.SetHealth(it.id, it.r)
	}
	return results
}
