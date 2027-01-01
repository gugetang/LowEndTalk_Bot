package bot

// 网页后台：账号密码登录（签名 session cookie），左侧导航
// （仪表盘 / AI 设置 / Telegram / 扫描设置（含出口管理）/ 日志），
// 冷灰蓝单色主题。默认端口 3344

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const sessionCookie = "letbot_session"

// RunAdmin 启动后台 HTTP 服务，直到 ctx 取消。
func RunAdmin(ctx context.Context) error {
	cfg := LoadConfig()
	addr := fmt.Sprintf("%s:%d", cfg.AdminHost, cfg.AdminPort)
	srv := &http.Server{Addr: addr, Handler: NewAdminHandler()}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	log.Printf("LowEndTalk_Bot admin 启动，监听 %s", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// NewAdminHandler 构建后台路由（测试也可直接使用）。
func NewAdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /login", handleLoginPage)
	mux.HandleFunc("POST /login", handleLogin)
	mux.HandleFunc("POST /logout", requireAuth(handleLogout))
	mux.HandleFunc("GET /{$}", handleHome)
	mux.HandleFunc("POST /api/subscribe", handleSubscribe)
	mux.HandleFunc("POST /api/unsubscribe", handleUnsubscribe)
	mux.HandleFunc("GET /admin", requireAuth(handleDashboard))
	mux.HandleFunc("GET /settings", requireAuth(settingsPage("scan", []string{"扫描"})))
	mux.HandleFunc("POST /settings", requireAuth(handleSettingsSave))
	mux.HandleFunc("GET /settings/ai", requireAuth(settingsPage("ai", []string{"AI 提取"})))
	mux.HandleFunc("POST /settings/ai", requireAuth(handleSettingsSave))
	mux.HandleFunc("GET /settings/telegram", requireAuth(settingsPage("telegram", []string{"Telegram 推送", "Token设置"})))
	mux.HandleFunc("POST /settings/telegram", requireAuth(handleSettingsSave))
	mux.HandleFunc("POST /settings/telegram/test", requireAuth(handleTelegramTest))
	mux.HandleFunc("POST /settings/telegram/nodeatlas-token/generate", requireAuth(handleNodeAtlasTokenGenerate))
	mux.HandleFunc("POST /settings/telegram/nodeatlas-token/delete", requireAuth(handleNodeAtlasTokenDelete))
	mux.HandleFunc("GET /settings/scan", requireAuth(settingsPage("scan", []string{"扫描"})))
	mux.HandleFunc("POST /settings/scan", requireAuth(handleSettingsSave))
	mux.HandleFunc("GET /logs", requireAuth(handleLogsPage))
	mux.HandleFunc("GET /api/logs", requireAuth(handleAPILogs))
	mux.HandleFunc("GET /api/offers", handleOffersAPI)
	mux.HandleFunc("GET /api/offers/stream", handleOffersStream)
	mux.HandleFunc("GET /exits", requireAuth(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings/scan#exits", http.StatusSeeOther)
	}))
	mux.HandleFunc("POST /exits/add", requireAuth(handleExitAdd))
	mux.HandleFunc("POST /exits/update", requireAuth(handleExitUpdate))
	mux.HandleFunc("POST /exits/delete", requireAuth(handleExitDelete))
	mux.HandleFunc("POST /exits/toggle", requireAuth(handleExitToggle))
	mux.HandleFunc("POST /exits/test", requireAuth(handleExitTest))
	mux.HandleFunc("POST /exits/proxy", requireAuth(handleProxyToggle))
	return mux
}

// --- session ---

func sessionSecret(cfg *Config) []byte {
	if cfg.AdminSessionSecret != "" {
		return []byte(cfg.AdminSessionSecret)
	}
	sum := sha256.Sum256([]byte(cfg.AdminUsername + ":" + cfg.AdminPassword))
	return sum[:]
}

func makeSession(cfg *Config) string {
	expiry := time.Now().Add(time.Duration(cfg.AdminSessionHours) * time.Hour).Unix()
	payload := strconv.FormatInt(expiry, 10)
	mac := hmac.New(sha256.New, sessionSecret(cfg))
	mac.Write([]byte(payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

func validSession(cfg *Config, value string) bool {
	parts := strings.SplitN(value, ".", 2)
	if len(parts) != 2 {
		return false
	}
	expiry, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || time.Now().Unix() > expiry {
		return false
	}
	mac := hmac.New(sha256.New, sessionSecret(cfg))
	mac.Write([]byte(parts[0]))
	expected := hex.EncodeToString(mac.Sum(nil))
	return subtle.ConstantTimeCompare([]byte(expected), []byte(parts[1])) == 1
}

func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg := LoadConfig()
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || !validSession(cfg, cookie.Value) {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

// --- 登录 ---

func handleLoginPage(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	if cookie, err := r.Cookie(sessionCookie); err == nil && validSession(cfg, cookie.Value) {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	errMsg := ""
	if r.URL.Query().Get("err") == "1" {
		errMsg = `<p class="err">账号或密码错误</p>`
	}
	renderLogin(w, `
<div class="login-card">
  <h1>LowEndTalk_Bot</h1>
  <p class="muted">网页后台登录</p>
  `+errMsg+`
  <form method="post" action="/login">
    <label>账号<input name="username" autocomplete="username" required></label>
    <label>密码<input name="password" type="password" autocomplete="current-password" required></label>
    <button class="primary block" type="submit">登录</button>
  </form>
</div>`)
}

func handleLogin(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	_ = r.ParseForm()
	userOK := subtle.ConstantTimeCompare([]byte(r.FormValue("username")), []byte(cfg.AdminUsername)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(r.FormValue("password")), []byte(cfg.AdminPassword)) == 1
	if !userOK || !passOK {
		http.Redirect(w, r, "/login?err=1", http.StatusSeeOther)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    makeSession(cfg),
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   cfg.AdminSessionHours * 3600,
	})
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// --- 仪表盘 ---

func handleDashboard(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	state := LoadState()
	eng := state.Engine()
	history := state.History()

	today := time.Now().Format("2006-01-02")
	todayPushed := 0
	week := make([]int, 7)
	for _, h := range history {
		if t, err := time.Parse(time.RFC3339, h.At); err == nil {
			if t.Local().Format("2006-01-02") == today {
				todayPushed++
			}
			if d := int(time.Since(t.Local().Truncate(24*time.Hour)).Hours() / 24); d >= 0 && d < 7 {
				week[6-d]++
			}
		}
	}
	enabled, healthy := 0, 0
	var exitIP string
	var exitLatency int64
	for _, e := range cfg.Exits {
		if e.Enabled {
			enabled++
			if h := state.HealthOf(e.ID); h != nil && h.OK {
				healthy++
				if exitIP == "" {
					exitIP, exitLatency = h.IP, h.LatencyMS
				}
			}
		}
	}
	exitDot, exitValue, exitUnit := "dot-idle", "直连", ""
	exitSub := "未配置出口"
	if len(cfg.Exits) > 0 {
		exitValue = fmt.Sprintf("%d/%d", healthy, enabled)
		exitUnit = "正常"
		exitSub = fmt.Sprintf("%s · 共 %d 条出口",
			map[bool]string{true: "代理已开启", false: "代理已关闭"}[cfg.ProxyOn()], len(cfg.Exits))
		if exitIP != "" {
			exitSub = fmt.Sprintf("出口 %s · %dms", exitIP, exitLatency)
		}
		switch {
		case !cfg.ProxyOn():
			exitDot = "dot-idle"
		case enabled > 0 && healthy == enabled:
			exitDot = "dot-ok"
		case healthy > 0:
			exitDot = "dot-idle"
		default:
			exitDot = "dot-bad"
		}
	}
	engDot := "dot-idle"
	switch eng.Status {
	case "running", "sleeping":
		engDot = "dot-ok"
	case "blocked":
		engDot = "dot-bad"
	}
	recentSub := "今日暂无推送"
	if len(history) > 0 {
		recentSub = "最近推送 " + orDash(shortTime(history[0].At))
	}
	nextValue, nextUnit, nextSub := nextScanText(eng.NextScanAt, cfg)
	scanPct := 0
	if t, err := time.Parse(time.RFC3339, eng.NextScanAt); err == nil && cfg.ScanIntervalMax > 0 {
		remain := time.Until(t).Seconds()
		scanPct = int(100 - remain/float64(cfg.ScanIntervalMax)*100)
		if scanPct < 4 {
			scanPct = 4
		}
		if scanPct > 100 {
			scanPct = 100
		}
	}

	var b strings.Builder
	b.WriteString(flashHTML(r))
	b.WriteString(`<div class="stats">`)
	b.WriteString(statCardIcon("今日推送", strconv.Itoa(todayPushed), "条", recentSub, "", "blue", iconSend, sparklineSVG(week)))
	b.WriteString(statCardIcon("累计已推送", strconv.Itoa(eng.TotalPushed), "条", "去重库内帖子", "", "purple", iconLayers, barsSVG(week)))
	b.WriteString(statCardIcon("出口代理", exitValue, exitUnit, exitSub, exitDot, "green", iconGlobe, ""))
	b.WriteString(statCardIcon("下次扫描", nextValue, nextUnit, nextSub, engDot, "amber", iconClock,
		fmt.Sprintf(`<div class="scan-bar"><span style="width:%d%%"></span></div>`, scanPct)))
	b.WriteString(`</div>`)

	engPill := map[string]string{"running": "运行中", "sleeping": "等待扫描", "blocked": "被拦截"}[eng.Status]
	if engPill == "" {
		engPill = orDash(eng.Status)
	}
	b.WriteString(`<div class="dashboard-stack"><div class="card"><div class="card-head"><span class="head-icon blue">` + iconChip + `</span><h2>Engine 状态</h2><span class="pill"><span class="dot ` + engDot + `"></span>` + esc(engPill) + `</span></div><table class="kv">`)
	rows := [][2]string{
		{"状态", eng.Status},
		{"上次扫描", shortTime(eng.LastScanAt)},
		{"上次结果", eng.LastResult},
		{"下次扫描", shortTime(eng.NextScanAt)},
		{"最近错误", eng.LastError},
		{"扫描分类", strings.Join(cfg.Categories(), "，")},
		{"数据源", cfg.FeedModeNormalized()},
	}
	for _, row := range rows {
		b.WriteString("<tr><th>" + esc(row[0]) + "</th><td>" + esc(orDash(row[1])) + "</td></tr>")
	}
	b.WriteString(`</table></div>`)

	b.WriteString(`<div class="card"><div class="card-head"><span class="head-icon blue">` + iconClock + `</span><h2>最近推送</h2><span class="muted small">最近 10 条推送记录</span></div>`)
	b.WriteString(historyListHTML(history, 10))
	b.WriteString(`</div></div>`)
	renderPage(w, "仪表盘", "dashboard", b.String())
}

func statCard(label, value, unit, sub, dot string) string {
	return statCardIcon(label, value, unit, sub, dot, "blue", iconSend, "")
}

const (
	iconSend   = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M22 2 11 13"/><path d="M22 2 15 22l-4-9-9-4Z"/></svg>`
	iconLayers = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m12 2 9 5-9 5-9-5 9-5Z"/><path d="m3 12 9 5 9-5"/><path d="m3 17 9 5 9-5"/></svg>`
	iconGlobe  = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M2 12h20"/><path d="M12 2a15.3 15.3 0 0 1 4 10 15.3 15.3 0 0 1-4 10 15.3 15.3 0 0 1-4-10 15.3 15.3 0 0 1 4-10Z"/></svg>`
	iconClock  = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="10"/><path d="M12 6v6l4 2"/></svg>`
	iconChip   = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="5" y="5" width="14" height="14" rx="2"/><rect x="10" y="10" width="4" height="4"/><path d="M9 2v3M15 2v3M9 19v3M15 19v3M2 9h3M2 15h3M19 9h3M19 15h3"/></svg>`
)

func statCardIcon(label, value, unit, sub, dot, color, icon, deco string) string {
	dotHTML := ""
	if dot != "" {
		dotHTML = `<span class="dot ` + dot + `"></span>`
	}
	unitHTML := ""
	if unit != "" {
		unitHTML = `<span class="stat-unit">` + esc(unit) + `</span>`
	}
	return `<div class="stat"><div class="stat-top"><span class="stat-icon ` + color + `">` + icon +
		`</span><span class="stat-label">` + esc(label) + `</span>` + dotHTML +
		`</div><div class="stat-value">` + esc(value) + unitHTML + `</div>` + deco +
		`<div class="stat-sub">` + esc(sub) + `</div></div>`
}

// sparklineSVG 近7天推送折线（真实数据，全零时画平线）。
func sparklineSVG(week []int) string {
	max := 1
	for _, v := range week {
		if v > max {
			max = v
		}
	}
	var pts []string
	for i, v := range week {
		pts = append(pts, fmt.Sprintf("%d,%d", i*16, 30-v*26/max))
	}
	return `<svg class="stat-deco" viewBox="0 0 96 32" preserveAspectRatio="none"><polyline points="` +
		strings.Join(pts, " ") + `" fill="none" stroke="#3b8bff" stroke-width="2"/></svg>`
}

// barsSVG 近7天推送柱状（真实数据）。
func barsSVG(week []int) string {
	max := 1
	for _, v := range week {
		if v > max {
			max = v
		}
	}
	var b strings.Builder
	b.WriteString(`<svg class="stat-deco" viewBox="0 0 96 32">`)
	for i, v := range week {
		h := 2 + v*28/max
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="8" height="%d" rx="1.5" fill="#7c6cf0" opacity="%.2f"/>`,
			i*14, 32-h, h, 0.45+0.55*float64(i)/6)
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// nextScanText 把下次扫描时间转成倒计时大字 + 具体时间副信息。
func nextScanText(next string, cfg *Config) (value, unit, sub string) {
	interval := fmt.Sprintf("间隔 %d–%d 秒", cfg.ScanIntervalMin, cfg.ScanIntervalMax)
	t, err := time.Parse(time.RFC3339, next)
	if err != nil {
		return "—", "", interval
	}
	d := time.Until(t)
	switch {
	case d <= 0:
		value, unit = "即将", "扫描"
	case d < time.Minute:
		value, unit = strconv.Itoa(int(d.Seconds())+1), "秒后"
	case d < time.Hour:
		value, unit = strconv.Itoa(int(d.Minutes())+1), "分钟后"
	default:
		value, unit = t.Local().Format("15:04"), ""
	}
	return value, unit, t.Local().Format("01-02 15:04:05") + " · " + interval
}

func historyListHTML(history []HistoryRecord, limit int) string {
	if len(history) == 0 {
		return `<p class="muted">暂无推送记录</p>`
	}
	if limit > 0 && len(history) > limit {
		history = history[:limit]
	}
	var b strings.Builder
	b.WriteString(`<ul class="push-list">`)
	for _, h := range history {
		b.WriteString(`<li><div class="push-main"><a href="` + esc(h.URL) +
			`" target="_blank" rel="noopener">` + esc(h.Title) + `</a>`)
		if h.Summary != "" {
			b.WriteString(`<div class="push-summary">` + esc(h.Summary) + `</div>`)
		}
		b.WriteString(`</div><span class="push-time">` + esc(shortTime(h.At)) + `</span></li>`)
	}
	b.WriteString(`</ul>`)
	return b.String()
}

// --- 日志 ---

// handleAPILogs 返回最近运行日志纯文本（日志页自动刷新用）。
func handleAPILogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	lines := RuntimeLogLines()
	if len(lines) == 0 {
		fmt.Fprintln(w, "暂无运行日志")
		return
	}
	fmt.Fprintln(w, strings.Join(lines, "\n"))
}

func handleLogsPage(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	b.WriteString(flashHTML(r))

	// 只保留运行日志（最近 500 行，自动刷新）；统计/Engine/推送历史在仪表盘。
	logText := strings.Join(RuntimeLogLines(), "\n")
	if logText == "" {
		logText = "暂无运行日志"
	}
	b.WriteString(`<div class="card"><div class="log-head"><h2>运行日志</h2>
<label class="log-auto"><input type="checkbox" id="log-auto" checked> 自动刷新（5 秒）</label>
<button type="button" onclick="refreshLogs()">刷新</button></div>
<pre class="logbox" id="logbox">` + esc(logText) + `</pre>
<p class="muted">最近 500 行，进程重启后清空；完整日志见容器日志（docker logs）。</p></div>
<script>
var logbox=document.getElementById('logbox');
function scrollLogs(){logbox.scrollTop=logbox.scrollHeight;}
function refreshLogs(){
  fetch('/api/logs').then(function(r){return r.text();}).then(function(t){
    var nearBottom=logbox.scrollHeight-logbox.scrollTop-logbox.clientHeight<60;
    logbox.textContent=t.replace(/\n$/,'');
    if(nearBottom)scrollLogs();
  }).catch(function(){});
}
scrollLogs();
setInterval(function(){if(document.getElementById('log-auto').checked)refreshLogs();},5000);
</script>`)
	renderPage(w, "日志", "logs", b.String())
}

// --- 设置（按组拆页） ---

var settingsTitles = map[string]string{
	"ai":       "AI 设置",
	"telegram": "Telegram",
	"scan":     "扫描设置",
}

func settingsPage(active string, groups []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		renderSettingsPage(w, r, active, groups, "")
	}
}

// renderSettingsPage 渲染设置页；nodeAtlasExtra 为 NodeAtlas 卡片内的一次性
// 附加内容（如刚生成的 Token，只在生成响应里出现，不进 URL/不回显）。
func renderSettingsPage(w http.ResponseWriter, r *http.Request, active string, groups []string, nodeAtlasExtra string) {
	{
		cfg := LoadConfig()
		byGroup := map[string][]FieldMeta{}
		for _, f := range cfg.EditableFields() {
			byGroup[f.Group] = append(byGroup[f.Group], f)
		}
		var b strings.Builder
		b.WriteString(flashHTML(r))
		formPath := r.URL.Path
		if active == "telegram" {
			formPath = "/settings/telegram"
		}
		b.WriteString(`<form method="post" action="` + esc(formPath) + `">`)
		b.WriteString(`<input type="hidden" name="_scope" value="` + esc(strings.Join(groups, ",")) + `">`)
		baseURL := ""
		for _, f := range cfg.EditableFields() {
			if f.Key == "AI_BASE_URL" {
				baseURL = f.Value
			}
		}
		for i, group := range groups {
			b.WriteString(`<div class="card"><h2>` + esc(group) + `</h2><div class="form-grid">`)
			for _, f := range byGroup[group] {
				b.WriteString(fieldHTMLWithBase(f, baseURL))
			}
			b.WriteString(`</div>`)
			if group == "Token设置" {
				b.WriteString(nodeAtlasTokenHTML(cfg))
				b.WriteString(nodeAtlasExtra)
				b.WriteString(`<p class="muted">使用说明：接收方（如 NodeAtlas）填本站域名 + Token 保持长连接，本站提取到优惠后立即实时推送，本站不用填接收方地址，接收方也不用定时拉取。接口：GET /api/offers/stream?since=0，请求头 X-Ingest-Token: &lt;Token&gt;（或 Authorization: Bearer &lt;Token&gt;）；连接后先补推存量，随后每条新优惠以 SSE event: offer 实时推送，断线重连带最后 seq 补齐。开关关或未设 Token 时接口拒绝访问。Token 输入框留空保存不修改；「添加 Token」生成并直接保存新值、只显示一次，「删除 Token」清空保存值，两者都不保存本页其它未保存修改。</p>`)
			}
			if i == len(groups)-1 {
				// 保存按钮在卡片右下角（所有设置页统一）；Telegram 页另加测试按钮。
				b.WriteString(`<div class="actions actions-right">`)
				if active == "telegram" {
					b.WriteString(`<button type="submit" formaction="/settings/telegram/test">测试 Telegram</button>`)
				}
				b.WriteString(`<button class="primary" type="submit">保存设置</button></div>`)
			}
			b.WriteString(`</div>`)
		}
		b.WriteString(`</form>`)
		if active == "scan" {
			b.WriteString(exitsSectionHTML(cfg))
		}
		renderPage(w, settingsTitles[active], active, b.String())
	}
}

func groupIcon(group string) string {
	switch group {
	case "Telegram 推送":
		return iconSend
	case "Token设置":
		return iconLayers
	case "扫描":
		return iconGlobe
	default:
		return iconChip
	}
}

func fieldHTML(f FieldMeta) string { return fieldHTMLWithBase(f, "") }

// fieldHTMLWithBase 同 fieldHTML，另带当前接口地址，供模型下拉按接口联动。
func fieldHTMLWithBase(f FieldMeta, baseURL string) string {
	label := esc(f.Label)
	switch {
	case f.Kind == "bool":
		checked := ""
		if f.Value == "true" {
			checked = " checked"
		}
		return `<label class="switch switch-row"><span>` + esc(f.Label) + `</span><input type="checkbox" name="` + esc(f.Key) + `"` + checked + `><span class="track"></span></label>`
	case f.Secret:
		placeholder := "未设置"
		if f.IsSet {
			placeholder = "已设置，留空不修改"
		}
		return `<label>` + label + `<input name="` + esc(f.Key) +
			`" type="password" placeholder="` + placeholder + `" autocomplete="off"></label>`
	case f.Kind == "int":
		return `<label>` + label + `<input name="` + esc(f.Key) +
			`" type="number" value="` + esc(f.Value) + `"></label>`
	default:
		if f.Key == "EXTRACT_MODE" {
			return extractModeHTML(f)
		}
		// datalist 在手机 Chrome 上不显示下拉箭头，这三个字段用真 select + 自定义输入框。
		switch f.Key {
		case "AI_BASE_URL":
			return presetSelectHTML(f, aiBaseURLPresets, "https://api.openai.com/v1")
		case "AI_MODEL":
			models := aiModelsForBase(baseURL)
			return presetSelectHTML(f, models, models[0])
		case "AI_MODEL_FALLBACKS":
			models := aiModelsForBase(baseURL)
			ph := models[0]
			if len(models) > 1 {
				ph = models[1]
			}
			return presetSelectHTML(f, models, ph)
		}
		return `<label>` + label + `<input name="` + esc(f.Key) +
			`" value="` + esc(f.Value) + `"></label>`
	}
}

// extractModeHTML 渲染提取方式下拉：auto / ai / translate / none。
// 选 translate/none 时隐藏 AI 接口字段区（name 以 AI_ 开头的字段），选 auto/ai 显示。
func extractModeHTML(f FieldMeta) string {
	label := esc(f.Label)
	mode := f.Value
	if mode != "ai" && mode != "translate" && mode != "none" {
		mode = "auto"
	}
	var b strings.Builder
	b.WriteString(`<label>` + label)
	b.WriteString(`<select name="EXTRACT_MODE" id="sel-EXTRACT_MODE" onchange="extractModeSync()">`)
	for _, opt := range []struct{ value, text string }{
		{"auto", "自动（AI → 谷歌翻译 → 原文）"},
		{"ai", "仅 AI 提取（OpenAI 兼容接口）"},
		{"translate", "仅谷歌翻译（免 Key，纯文本提取后译中文）"},
		{"none", "仅原文（纯文本，不翻译）"},
	} {
		sel := ""
		if opt.value == mode {
			sel = " selected"
		}
		b.WriteString(`<option value="` + opt.value + `"` + sel + `>` + esc(opt.text) + `</option>`)
	}
	b.WriteString(`</select></label>`)
	b.WriteString(`<p class="muted" id="extract-mode-hint" style="grid-column:1/-1;margin:0"></p>`)
	b.WriteString(`<script>
function extractModeSync(){var s=document.getElementById('sel-EXTRACT_MODE');if(!s)return;var show=s.value==='auto'||s.value==='ai';
document.querySelectorAll('input[name^="AI_"],select[id^="sel-AI_"]').forEach(function(el){var l=el.closest('label');if(l)l.style.display=show?'':'none'});
var h=document.getElementById('extract-mode-hint');if(h)h.textContent=s.value==='auto'?'自动模式：配了 AI Key 优先 AI 提取，没有或失败自动谷歌翻译，翻译也失败原文推送。':(s.value==='translate'?'仅谷歌翻译：纯文本提取商家/价格/链接，标题译成中文推送，无需 AI Key。':(s.value==='none'?'仅原文：不接 AI、不翻译，直接推送纯文本提取结果。':''))}
document.addEventListener('DOMContentLoaded',extractModeSync);
</script>`)
	return b.String()
}

// presetSelectHTML 渲染预设下拉框：预设 + 「自定义…」。
// 真正提交的仍是同名 input（字段名不变，保存逻辑不变）；
// 选预设时 JS 把值同步进 input 并隐藏它，选自定义时显示 input 填任意值。
// 已存值不在预设里时自动选中自定义并回填；空值选中「未设置」。
func presetSelectHTML(f FieldMeta, presets []string, placeholder string) string {
	label := esc(f.Label)
	inPresets := false
	for _, p := range presets {
		if p == f.Value {
			inPresets = true
		}
	}
	custom := f.Value != "" && !inPresets
	var b strings.Builder
	b.WriteString(`<label>` + label)
	b.WriteString(`<select id="sel-` + esc(f.Key) + `" onchange="presetSync('` + esc(f.Key) + `')">`)
	sel := ""
	if f.Value == "" {
		sel = " selected"
	}
	b.WriteString(`<option value=""` + sel + `>（未设置，默认 ` + esc(placeholder) + `）</option>`)
	for _, p := range presets {
		sel = ""
		if p == f.Value {
			sel = " selected"
		}
		b.WriteString(`<option value="` + esc(p) + `"` + sel + `>` + esc(p) + `</option>`)
	}
	sel = ""
	if custom {
		sel = " selected"
	}
	b.WriteString(`<option value="__custom__"` + sel + `>自定义…</option></select>`)
	style := ` style="display:none"`
	if custom {
		style = ""
	}
	b.WriteString(`<input name="` + esc(f.Key) + `" id="inp-` + esc(f.Key) +
		`" value="` + esc(f.Value) + `" placeholder="` + esc(placeholder) + `"` + style + `>`)
	b.WriteString(`</label>`)
	if f.Key == "AI_BASE_URL" { // 联动脚本只输出一次
		b.WriteString(aiLinkageScript())
	}
	return b.String()
}

// aiProvider 是一个预设接口及其对应模型列表（接口-模型联动）。
type aiProvider struct {
	URL    string
	Models []string
}

var aiProviders = []aiProvider{
	{"https://api.openai.com/v1", []string{"gpt-5.2", "gpt-5.4-mini", "gpt-5-mini", "gpt-5-nano", "gpt-4.1", "gpt-4.1-mini", "gpt-4o", "gpt-4o-mini", "o4-mini"}},
	{"https://openrouter.ai/api/v1", []string{"openai/gpt-5.2", "anthropic/claude-sonnet-4-5", "google/gemini-2.5-flash", "deepseek/deepseek-chat"}},
	{"https://api.deepseek.com/v1", []string{"deepseek-chat", "deepseek-reasoner"}},
	{"https://dashscope.aliyuncs.com/compatible-mode/v1", []string{"qwen-max", "qwen-plus", "qwen-turbo"}},
	{"https://open.bigmodel.cn/api/paas/v4", []string{"glm-4.6", "glm-4.5-air"}},
	{"https://api.moonshot.cn/v1", []string{"kimi-k2", "moonshot-v1-8k"}},
	{"https://api.siliconflow.cn/v1", []string{"deepseek-ai/DeepSeek-V3", "Qwen/Qwen3-235B-A22B", "THUDM/GLM-4-32B-0414"}},
	{"https://generativelanguage.googleapis.com/v1beta/openai/", []string{"gemini-2.5-flash", "gemini-2.5-pro"}},
	{"https://api.x.ai/v1", []string{"grok-4", "grok-4-fast"}},
	{"https://api.groq.com/openai/v1", []string{"llama-3.3-70b-versatile", "openai/gpt-oss-120b"}},
}

// aiBaseURLPresets 是 AI 设置页接口地址下拉框的预设（另有「自定义…」可自由输入）。
var aiBaseURLPresets = func() []string {
	out := make([]string, len(aiProviders))
	for i, p := range aiProviders {
		out[i] = p.URL
	}
	return out
}()

// aiAllModelPresets 是全部预设模型（去重保序），自定义接口时用。
var aiAllModelPresets = func() []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range aiProviders {
		for _, m := range p.Models {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	return out
}()

// aiModelsForBase 返回接口地址对应的模型列表：
// 预设接口只给该接口的模型；未设置按默认 OpenAI；自定义接口给全部预设。
func aiModelsForBase(baseURL string) []string {
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		return aiProviders[0].Models
	}
	for _, p := range aiProviders {
		if p.URL == baseURL {
			return p.Models
		}
	}
	return aiAllModelPresets
}

// aiLinkageScript 输出接口-模型联动脚本：
// 主动切换到预设接口时，模型下拉只剩该接口模型+自定义，
// 主模型自动选第一个、备用选第二个；切到自定义接口时显示全部预设并保留当前模型值。
func aiLinkageScript() string {
	byURL := map[string][]string{}
	for _, p := range aiProviders {
		byURL[p.URL] = p.Models
	}
	data, _ := json.Marshal(map[string]any{"byURL": byURL, "all": aiAllModelPresets})
	return `<script>var AI_PROVIDERS=` + string(data) + `;
function presetSync(k){var s=document.getElementById('sel-'+k),i=document.getElementById('inp-'+k);if(s.value==='__custom__'){i.style.display='';i.focus()}else{i.style.display='none';i.value=s.value}if(k==='AI_BASE_URL'){aiLinkModels(s.value)}}
function aiFillModels(k,models,autoIdx){var s=document.getElementById('sel-'+k),i=document.getElementById('inp-'+k);if(!s||!i)return;var cur=i.value;s.innerHTML='';var ph=models[Math.min(autoIdx,models.length-1)];var o=document.createElement('option');o.value='';o.textContent='（未设置，默认 '+ph+'）';s.appendChild(o);models.forEach(function(m){var op=document.createElement('option');op.value=m;op.textContent=m;s.appendChild(op)});var oc=document.createElement('option');oc.value='__custom__';oc.textContent='自定义…';s.appendChild(oc);i.placeholder=ph;
if(autoIdx>=0&&models.length){s.value=models[Math.min(autoIdx,models.length-1)];i.value=s.value;i.style.display='none'}
else if(models.indexOf(cur)>=0){s.value=cur;i.style.display='none'}
else if(cur){s.value='__custom__';i.style.display=''}
else{s.value='';i.value='';i.style.display='none'}}
function aiLinkModels(base){if(base==='__custom__'){aiFillModels('AI_MODEL',AI_PROVIDERS.all,-1);aiFillModels('AI_MODEL_FALLBACKS',AI_PROVIDERS.all,-1);return}
var models=AI_PROVIDERS.byURL[base]||AI_PROVIDERS.byURL['https://api.openai.com/v1'];
aiFillModels('AI_MODEL',models,0);aiFillModels('AI_MODEL_FALLBACKS',models,1)}
</script>`
}

func handleSettingsSave(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	_ = r.ParseForm()
	scope := map[string]bool{}
	for _, g := range strings.Split(r.FormValue("_scope"), ",") {
		if g = strings.TrimSpace(g); g != "" {
			scope[g] = true
		}
	}
	updates := map[string]any{}
	for _, f := range cfg.EditableFields() {
		if len(scope) > 0 && !scope[f.Group] {
			continue // 分页表单只更新本页字段，避免其它组 bool 被清零
		}
		raw, present := r.Form[f.Key]
		switch {
		case f.Kind == "bool":
			updates[f.Key] = present && len(raw) > 0
		case f.Secret:
			if present && strings.TrimSpace(raw[0]) != "" {
				updates[f.Key] = strings.TrimSpace(raw[0])
			}
		case f.Kind == "int":
			if present {
				if n, err := strconv.Atoi(strings.TrimSpace(raw[0])); err == nil {
					updates[f.Key] = n
				}
			}
		default:
			if present {
				value := strings.TrimSpace(raw[0])
				if f.Key == "EXTRACT_MODE" {
					// config.json 里存 extract_mode，非法值按 auto
					if value != "ai" && value != "translate" && value != "none" {
						value = "auto"
					}
					updates["extract_mode"] = value
				} else {
					updates[f.Key] = value
				}
			}
		}
	}
	back := r.URL.Path
	if err := SaveConfigUpdates(updates); err != nil {
		redirectMsg(w, r, back, "保存失败: "+err.Error())
		return
	}
	redirectMsg(w, r, back, "设置已保存")
}

// sendTelegramForTest 可替换的发送函数（测试注入 mock，避免真发）。
var sendTelegramForTest = SendTelegram

// handleTelegramTest 用表单当前 Token/Chat ID（留空用已保存值）发一条测试消息，
// 走出口开关逻辑（SendTelegram 固定 follow，代理关则直连），结果回页面提示。
func handleTelegramTest(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	_ = r.ParseForm()
	if v := strings.TrimSpace(r.FormValue("TG_BOT_TOKEN")); v != "" {
		cfg.TGBotToken = v
	}
	if v := strings.TrimSpace(r.FormValue("TG_CHAT_ID")); v != "" {
		cfg.TGChatID = v
	}
	cfg.TGDisableWebPreview = r.FormValue("TG_DISABLE_WEB_PREVIEW") != ""
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	text := "✅ LowEndTalk_Bot 测试消息\nTelegram 推送配置正常。"
	if err := sendTelegramForTest(r.Context(), cfg, em, text); err != nil {
		redirectMsg(w, r, "/settings/telegram", "测试失败: "+err.Error())
		return
	}
	redirectMsg(w, r, "/settings/telegram", "测试消息已发送，请查看 Telegram")
}

// --- Token 设置（优惠 API Token 管理） ---

// nodeAtlasTokenHTML 渲染 Token设置 卡片内的 Token 状态与添加/删除按钮。
// 按钮用 formaction 提交到专用端点，立即生效，不保存本页其它未保存修改。
func nodeAtlasTokenHTML(cfg *Config) string {
	locked := NodeAtlasTokenEnvLocked()
	status := "Token 状态：未设置"
	switch {
	case locked:
		status = "Token 状态：已设置（环境变量，env 锁定）"
	case cfg.NodeAtlasToken != "":
		status = "Token 状态：已设置（后台保存，留空不修改）"
	}
	genDisabled, delDisabled := "", ""
	if locked {
		genDisabled = " disabled"
	}
	if !locked && cfg.NodeAtlasToken == "" {
		delDisabled = " disabled"
	}
	delConfirm := "确认删除已保存的 Token？删除后优惠 API 将拒绝访问，直到重新填入或添加。"
	if locked {
		delConfirm = "环境变量已锁定：删除只清空后台保存值，当前环境变量 Token 仍生效。确认清空后台保存值？"
	}
	var b strings.Builder
	if locked {
		b.WriteString(`<p class="flash token-warn">环境变量 NODEATLAS_INGEST_TOKEN 已设置并优先覆盖后台保存值（env 锁定）：「添加 Token」不生效；「删除 Token」只清空后台保存值，不会改变当前生效 Token。要改用后台管理，请先移除部署环境变量并重建容器。</p>`)
	}
	b.WriteString(`<div class="actions token-actions"><span class="muted">` + esc(status) + `</span>` +
		`<button type="submit" formaction="/settings/telegram/nodeatlas-token/generate" formnovalidate` + genDisabled +
		` onclick="return confirm('生成新 Token 将直接保存并覆盖现有 Token，旧 Token 立即失效。确认生成？')">添加 Token</button>` +
		`<button class="danger" type="submit" formaction="/settings/telegram/nodeatlas-token/delete" formnovalidate` + delDisabled +
		` onclick="return confirm('` + delConfirm + `')">删除 Token</button></div>`)
	return b.String()
}

// nodeAtlasTokenOnceHTML 一次性显示刚生成的 Token（可复制），之后不回显。
func nodeAtlasTokenOnceHTML(token string) string {
	return `<div class="token-once" role="status"><p><strong>新 Token 已生成并保存，只显示这一次。</strong>请立即复制到接收方（如 NodeAtlas）后台；刷新或离开本页后不再回显，丢失只能重新生成。</p>` +
		`<div class="token-row"><input id="nodeatlas-new-token" readonly value="` + esc(token) +
		`" autocomplete="off" spellcheck="false"><button type="button" onclick="copyNodeAtlasToken(this)">复制</button></div></div>` +
		`<script>function copyNodeAtlasToken(btn){var i=document.getElementById('nodeatlas-new-token');i.select();i.setSelectionRange(0,i.value.length);function done(){btn.textContent='已复制'}if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(i.value).then(done).catch(function(){document.execCommand('copy');done()})}else{document.execCommand('copy');done()}}</script>`
}

// generateNodeAtlasToken 生成随机 32 字节 hex Token（64 个十六进制字符）。
func generateNodeAtlasToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// handleNodeAtlasTokenGenerate 生成并直接保存新 Token，一次性显示可复制。
// Token 只出现在本次响应正文（no-store），不进重定向 URL，之后不回显。
func handleNodeAtlasTokenGenerate(w http.ResponseWriter, r *http.Request) {
	if NodeAtlasTokenEnvLocked() {
		redirectMsg(w, r, "/settings/telegram",
			"环境变量 NODEATLAS_INGEST_TOKEN 已锁定（env 锁定），生成不生效：请先移除环境变量并重建容器，再用后台添加")
		return
	}
	token, err := generateNodeAtlasToken()
	if err != nil {
		redirectMsg(w, r, "/settings/telegram", "添加 Token 失败: "+err.Error())
		return
	}
	if err := SaveConfigUpdates(map[string]any{"NODEATLAS_INGEST_TOKEN": token}); err != nil {
		redirectMsg(w, r, "/settings/telegram", "保存 Token 失败: "+err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	renderSettingsPage(w, r, "telegram",
		[]string{"Telegram 推送", "Token设置"}, nodeAtlasTokenOnceHTML(token))
}

// handleNodeAtlasTokenDelete 清空后台保存的 Token。env 锁定时当前生效值
// 来自环境变量，删除对当前生效 Token 不生效，明确提示。
func handleNodeAtlasTokenDelete(w http.ResponseWriter, r *http.Request) {
	locked := NodeAtlasTokenEnvLocked()
	if err := SaveConfigUpdates(map[string]any{"NODEATLAS_INGEST_TOKEN": ""}); err != nil {
		redirectMsg(w, r, "/settings/telegram", "删除 Token 失败: "+err.Error())
		return
	}
	if locked {
		redirectMsg(w, r, "/settings/telegram",
			"已清空后台保存的 Token，但环境变量 NODEATLAS_INGEST_TOKEN 仍锁定生效，当前 Token 未改变（删除对当前生效值不生效）")
		return
	}
	redirectMsg(w, r, "/settings/telegram", "Token 已删除")
}

// --- 出口管理 ---

// exitsSectionHTML 出口代理分区（整合在扫描设置页）：使用代理开关 + 出口列表 + 新增，
// 一个卡片。策略固定内部逻辑（直连优先、失败切代理、代理间轮换），不暴露配置。
func exitsSectionHTML(cfg *Config) string {
	state := LoadState()
	on := cfg.ProxyOn()
	var b strings.Builder
	b.WriteString(`<div id="exits"></div><div class="card">`)
	checked := ""
	if on {
		checked = " checked"
	}
	b.WriteString(`<form method="post" action="/exits/proxy" class="proxy-switch">
<label class="switch switch-row" style="border:0;padding:0"><span>网络出口</span><input type="checkbox" name="proxy_enabled"` + checked +
		` onchange="this.form.submit()"><span class="track"></span></label>
<span class="muted">` + map[bool]string{
		true:  "直连优先，失败自动切代理",
		false: "已关闭，全部直连（出口配置保留）",
	}[on] + `</span></form>`)
	offClass := ""
	if !on {
		offClass = ` class="exits-off"`
	}
	b.WriteString(`<div` + offClass + `>`)
	if len(cfg.Exits) == 0 {
		b.WriteString(`<p class="muted">暂无出口，抓取将直连。可在下方添加，或用环境变量 EXIT_PROXIES 设置默认出口。</p>`)
	} else {
		b.WriteString(`<div class="exit-cards">`)
		for _, e := range cfg.Exits {
			b.WriteString(exitRowHTML(e, state.HealthOf(e.ID)))
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>
<div class="actions actions-right" style="margin-top:10px"><button class="primary" type="button" id="add-exit-btn"
onclick="var f=document.getElementById('add-exit-form');var open=f.style.display!=='none';f.style.display=open?'none':'block';this.textContent=open?'添加代理':'收起'">添加代理</button></div>
<form method="post" action="/exits/add" id="add-exit-form" style="display:none"><div class="form-grid">
<label>名称/备注<input name="note" placeholder="如 香港节点"></label>
<label>代理地址（http/https/socks5/socks5h，可带账号密码）
<input name="url" placeholder="socks5://user:pass@host:1080" required></label>
<label class="switch switch-row"><span>启用</span><input type="checkbox" name="enabled" checked><span class="track"></span></label>
</div><div class="actions"><button class="primary" type="submit">添加</button></div>
</form></div>`)
	return b.String()
}

func exitRowHTML(e Exit, health *HealthResult) string {
	scheme, addr := proxyParts(e.URL)
	name := e.Note
	if name == "" {
		name = e.ID
	}
	ip, latency := "-", "-"
	if health != nil {
		if health.IP != "" {
			ip = health.IP
		}
		if health.LatencyMS > 0 {
			latency = strconv.FormatInt(health.LatencyMS, 10) + " ms"
		}
	}
	var b strings.Builder
	b.WriteString(`<div class="exit-card"><div class="exit-head">` + exitDotHTML(e, health) +
		`<span class="exit-name">` + esc(name) + `</span>` + exitPillHTML(e, health) + `</div>` +
		`<div class="muted">` + esc(scheme) + ` · ` + esc(addr) + `</div>` +
		`<div class="exit-foot"><span class="muted">出口 IP ` + esc(ip) + ` · 延迟 ` + esc(latency) + `</span><span class="row-actions">
<form method="post" action="/exits/test" class="inline"><input type="hidden" name="id" value="` + esc(e.ID) + `"><button type="submit">测试</button></form>
<form method="post" action="/exits/toggle" class="inline"><input type="hidden" name="id" value="` + esc(e.ID) + `"><button type="submit">` +
		map[bool]string{true: "禁用", false: "启用"}[e.Enabled] + `</button></form>
<form method="post" action="/exits/delete" class="inline" onsubmit="return confirm('确认删除该出口？')"><input type="hidden" name="id" value="` + esc(e.ID) + `"><button class="danger" type="submit">删除</button></form>
</span></div>`)

	b.WriteString(`<details><summary>编辑</summary>
<form method="post" action="/exits/update">
<input type="hidden" name="id" value="` + esc(e.ID) + `"><div class="form-grid">
<label>代理地址（留空不修改）<input name="url" placeholder="` + esc(MaskProxyURL(e.URL)) + `"></label>
<label>备注<input name="note" value="` + esc(e.Note) + `"></label>
</div><div class="actions"><button class="primary" type="submit">保存</button></div>
</form></details></div>`)
	return b.String()
}

// proxyParts 拆代理 URL 为类型与地址（地址不含密码）。
func proxyParts(raw string) (scheme, addr string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "-", MaskProxyURL(raw)
	}
	addr = u.Host
	if u.User != nil && u.User.Username() != "" {
		addr = u.User.Username() + "@" + u.Host
	}
	return strings.ToUpper(u.Scheme), addr
}

func exitDotHTML(e Exit, h *HealthResult) string {
	if e.Enabled && h != nil && h.OK {
		return `<span class="dot dot-ok"></span>`
	}
	if e.Enabled && h != nil {
		return `<span class="dot dot-bad"></span>`
	}
	return `<span class="dot dot-idle"></span>`
}

func exitPillHTML(e Exit, h *HealthResult) string {
	text := "未检测"
	if !e.Enabled {
		text = "已禁用"
	} else if h != nil && h.OK {
		text = "正常"
	} else if h != nil {
		text = "失效"
	}
	return `<span class="pill" style="margin-left:8px">` + text + `</span>`
}

func exitStatusHTML(e Exit, h *HealthResult) string {
	if !e.Enabled {
		return `<span class="dot dot-idle"></span>已禁用`
	}
	if h == nil {
		return `<span class="dot dot-idle"></span>未检测`
	}
	if h.OK {
		return `<span class="dot dot-ok"></span>正常`
	}
	text := "失效"
	if h.LETStatus > 0 && !h.LETOK {
		text = "LET 打不开"
	}
	title := h.Error
	if h.CheckedAt != "" {
		title += "（" + shortTime(h.CheckedAt) + "）"
	}
	return `<span class="dot dot-bad"></span><span title="` + esc(title) + `">` + text + `</span>`
}

func nextExitID(exits []Exit) string {
	max := 0
	for _, e := range exits {
		if strings.HasPrefix(e.ID, "exit-") {
			if n, err := strconv.Atoi(strings.TrimPrefix(e.ID, "exit-")); err == nil && n > max {
				max = n
			}
		}
	}
	return "exit-" + strconv.Itoa(max+1)
}

func saveExits(exits []Exit) error {
	if exits == nil {
		exits = []Exit{}
	}
	sort.SliceStable(exits, func(i, j int) bool { return exits[i].ID < exits[j].ID })
	return SaveConfigUpdates(map[string]any{"exits": exits})
}

func handleExitAdd(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	_ = r.ParseForm()
	proxyURL, err := ValidateProxyURL(r.FormValue("url"))
	if err != nil {
		redirectMsg(w, r, "/settings/scan#exits", "添加失败: "+err.Error())
		return
	}
	exits := append(cfg.Exits, Exit{
		ID:      nextExitID(cfg.Exits),
		URL:     proxyURL,
		Note:    strings.TrimSpace(r.FormValue("note")),
		Enabled: r.FormValue("enabled") != "",
	})
	if err := saveExits(exits); err != nil {
		redirectMsg(w, r, "/settings/scan#exits", "保存失败: "+err.Error())
		return
	}
	redirectMsg(w, r, "/settings/scan#exits", "出口已添加")
}

func handleExitUpdate(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	_ = r.ParseForm()
	id := r.FormValue("id")
	for i := range cfg.Exits {
		if cfg.Exits[i].ID != id {
			continue
		}
		if raw := strings.TrimSpace(r.FormValue("url")); raw != "" {
			proxyURL, err := ValidateProxyURL(raw)
			if err != nil {
				redirectMsg(w, r, "/settings/scan#exits", "更新失败: "+err.Error())
				return
			}
			cfg.Exits[i].URL = proxyURL
		}
		cfg.Exits[i].Note = strings.TrimSpace(r.FormValue("note"))
		if err := saveExits(cfg.Exits); err != nil {
			redirectMsg(w, r, "/settings/scan#exits", "保存失败: "+err.Error())
			return
		}
		redirectMsg(w, r, "/settings/scan#exits", "出口已更新")
		return
	}
	redirectMsg(w, r, "/settings/scan#exits", "出口不存在")
}

func handleExitDelete(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	_ = r.ParseForm()
	id := r.FormValue("id")
	var exits []Exit
	for _, e := range cfg.Exits {
		if e.ID != id {
			exits = append(exits, e)
		}
	}
	if err := saveExits(exits); err != nil {
		redirectMsg(w, r, "/settings/scan#exits", "删除失败: "+err.Error())
		return
	}
	redirectMsg(w, r, "/settings/scan#exits", "出口已删除")
}

func handleExitToggle(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	_ = r.ParseForm()
	id := r.FormValue("id")
	for i := range cfg.Exits {
		if cfg.Exits[i].ID == id {
			cfg.Exits[i].Enabled = !cfg.Exits[i].Enabled
		}
	}
	if err := saveExits(cfg.Exits); err != nil {
		redirectMsg(w, r, "/settings/scan#exits", "保存失败: "+err.Error())
		return
	}
	redirectMsg(w, r, "/settings/scan#exits", "出口状态已切换")
}

func handleExitTest(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	state := LoadState()
	em := &ExitManager{Cfg: cfg, State: state}
	_ = r.ParseForm()
	id := r.FormValue("id")
	ctx := r.Context()
	if id != "" {
		if e := cfg.FindExit(id); e != nil {
			result := em.CheckExitHealth(ctx, *e)
			state.SetHealth(id, result)
			redirectMsg(w, r, "/settings/scan#exits", "出口 "+id+" 检测完成")
			return
		}
		redirectMsg(w, r, "/settings/scan#exits", "出口不存在")
		return
	}
	em.CheckAllHealth(ctx)
	redirectMsg(w, r, "/settings/scan#exits", "全部出口检测完成")
}

// handleProxyToggle 保存「使用代理」开关到 config.json 的 proxy_enabled。
func handleProxyToggle(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	on := r.FormValue("proxy_enabled") != ""
	if err := SaveConfigUpdates(map[string]any{"proxy_enabled": on}); err != nil {
		redirectMsg(w, r, "/settings/scan#exits", "保存失败: "+err.Error())
		return
	}
	redirectMsg(w, r, "/settings/scan#exits",
		map[bool]string{true: "代理已开启", false: "代理已关闭，全部直连"}[on])
}

// --- 页面骨架 ---

func esc(s string) string { return html.EscapeString(s) }

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// shortTime 把 RFC3339 时间转成本地 "01-02 15:04" 显示，解析失败原样返回。
func shortTime(s string) string {
	if s == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Local().Format("01-02 15:04")
	}
	return s
}

func flashHTML(r *http.Request) string {
	msg := r.URL.Query().Get("msg")
	if msg == "" {
		return ""
	}
	return `<p class="flash">` + esc(msg) + `</p>`
}

func redirectMsg(w http.ResponseWriter, r *http.Request, path, msg string) {
	if i := strings.Index(path, "#"); i >= 0 {
		path = path[:i] + "?msg=" + url.QueryEscape(msg) + path[i:]
	} else {
		path += "?msg=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

const projectFooterHTML = `<footer class="project-footer"><span>© 2026 LowEndTalk_Bot</span><span aria-hidden="true">·</span><a class="github-link" href="https://github.com/gugetang/LowEndTalk_Bot" target="_blank" rel="noopener noreferrer" aria-label="GitHub" title="GitHub"><svg viewBox="0 0 16 16" width="16" height="16" fill="currentColor" aria-hidden="true"><path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27s1.36.09 2 .27c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z"/></svg><span>GitHub</span></a></footer>`

var navItems = []struct{ key, label, href string }{
	{"dashboard", "仪表盘", "/admin"},
	{"ai", "AI 设置", "/settings/ai"},
	{"telegram", "Telegram", "/settings/telegram"},
	{"scan", "扫描设置", "/settings/scan"},
	{"logs", "日志", "/logs"},
}

func renderPage(w http.ResponseWriter, title, active, body string) {
	var nav strings.Builder
	for _, item := range navItems {
		class := ""
		if item.key == active {
			class = ` class="active"`
		}
		nav.WriteString(`<a href="` + item.href + `"` + class + `>` + item.label + `</a>`)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%s - LowEndTalk_Bot</title>
<script>(function(){var t=localStorage.getItem('let-theme');if(t!=='dark'&&t!=='light'){t=matchMedia('(prefers-color-scheme: light)').matches?'light':'dark'}document.documentElement.dataset.theme=t})();function toggleTheme(){var t=document.documentElement.dataset.theme==='light'?'dark':'light';document.documentElement.dataset.theme=t;localStorage.setItem('let-theme',t);document.querySelectorAll('.theme-btn').forEach(function(b){b.textContent=t==='light'?'🌙 深色':'☀️ 浅色'})}document.addEventListener('DOMContentLoaded',function(){var t=document.documentElement.dataset.theme;document.querySelectorAll('.theme-btn').forEach(function(b){b.textContent=t==='light'?'🌙 深色':'☀️ 浅色'})})</script>
<style>%s</style></head><body>
<div class="topbar"><button class="burger" onclick="document.body.classList.toggle('nav-open')" aria-label="菜单">☰</button><span class="brand">LowEndTalk_Bot</span><button type="button" class="theme-btn" onclick="toggleTheme()" aria-label="切换深色浅色">☀️ 浅色</button></div>
<div class="scrim" onclick="document.body.classList.remove('nav-open')"></div>
<aside class="sidebar">
<div class="brand">LowEndTalk_Bot</div>
<nav>%s</nav>
<div class="side-theme"><button type="button" class="theme-btn" onclick="toggleTheme()" aria-label="切换深色浅色">☀️ 浅色</button></div>
<form method="post" action="/logout" class="logout"><button type="submit">退出登录</button></form>
</aside>
<main><h1 class="page-title">%s</h1>%s`+projectFooterHTML+`</main>
</body></html>`, esc(title), adminCSS, nav.String(), esc(title), body)
}

func renderLogin(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>登录 - LowEndTalk_Bot</title>
<script>(function(){var t=localStorage.getItem('let-theme');if(t!=='dark'&&t!=='light'){t=matchMedia('(prefers-color-scheme: light)').matches?'light':'dark'}document.documentElement.dataset.theme=t})();function toggleTheme(){var t=document.documentElement.dataset.theme==='light'?'dark':'light';document.documentElement.dataset.theme=t;localStorage.setItem('let-theme',t);document.querySelectorAll('.theme-btn').forEach(function(b){b.textContent=t==='light'?'🌙 深色':'☀️ 浅色'})}document.addEventListener('DOMContentLoaded',function(){var t=document.documentElement.dataset.theme;document.querySelectorAll('.theme-btn').forEach(function(b){b.textContent=t==='light'?'🌙 深色':'☀️ 浅色'})})</script>
<style>%s</style></head><body class="login-page"><div class="login-theme"><button type="button" class="theme-btn" onclick="toggleTheme()" aria-label="切换深色浅色">☀️ 浅色</button></div><div class="login-wrap">%s`+projectFooterHTML+`</div></body></html>`, adminCSS, body)
}

// 冷灰蓝单色主题：深灰蓝背景、几乎无彩色，仅状态点用绿/红。
const adminCSS = `
:root{--bg:#060d1a;--panel:#0c1829;--sidebar:#081222;--border:#1c3350;--border-soft:#14263d;--text:#ccd7e4;--text-strong:#e4edf7;--text-head:#dde7f2;--muted:#7f8ea3;--muted2:#66788e;--faint:#5b6b7f;--link:#a9c2dc;--label:#a9bccd;--nav:#93a5ba;--hover:#10203a;--active:#12315e;--accent:#3b8bff;--input-border:#2a3a4f;--focus:#54708f;--btn:#1a2330;--btn-hover:#212e40;--primary:#2c4258;--primary-border:#3a5878;--primary-hover:#35506b;--primary-text:#eaf2fa;--code-bg:#1a2330;--code:#9db4cc;--log-bg:#0b0f15;--log-text:#b8c7da;--err:#d98a86;--switch-track:#2a3a4f;--switch-knob:#93a5ba}
html[data-theme="light"]{--bg:#f4f6f9;--panel:#ffffff;--sidebar:#eef1f6;--border:#d5dde8;--border-soft:#e3e9f1;--text:#33475e;--text-strong:#16283c;--text-head:#1d3249;--muted:#63758c;--muted2:#75879c;--faint:#93a5ba;--link:#3d6390;--label:#46596e;--nav:#52677e;--hover:#e2e9f2;--active:#d9e4f0;--accent:#54708f;--input-border:#bfcddd;--focus:#54708f;--btn:#e8edf4;--btn-hover:#dbe4ef;--primary:#35506b;--primary-border:#2c4258;--primary-hover:#2c4258;--primary-text:#ffffff;--code-bg:#e8edf4;--code:#3d6390;--log-bg:#f7f9fc;--log-text:#33475e;--err:#b13a35;--switch-track:#bfcddd;--switch-knob:#ffffff}
*{box-sizing:border-box}
html,body{overflow-x:hidden}
body{font-family:-apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif;background:var(--bg);color:var(--text);margin:0;font-size:14px}
a{color:var(--link);text-decoration:none}
a:hover{text-decoration:underline}
.muted{color:var(--muted);font-size:13px}
.small{font-size:12px}
.err{color:var(--err)}
code{background:var(--code-bg);color:var(--code);padding:2px 6px;border-radius:4px;font-size:12px;word-break:break-all}
h1{font-size:22px;margin:0 0 6px;font-weight:600}
h2{font-size:15px;margin:0 0 14px;font-weight:600;color:var(--text-head)}
.page-title{margin-bottom:18px}
/* 侧栏 */
.sidebar{position:fixed;inset:0 auto 0 0;width:208px;background:var(--sidebar);border-right:1px solid var(--border);display:flex;flex-direction:column;padding:20px 0;z-index:30}
.sidebar .brand{font-weight:700;font-size:16px;padding:0 20px 18px;color:var(--text-strong)}
.sidebar nav{display:flex;flex-direction:column;gap:2px;padding:0 10px}
.sidebar nav a{color:var(--nav);padding:9px 12px;border-radius:6px;border-left:2px solid transparent}
.sidebar nav a:hover{background:var(--hover);text-decoration:none;color:var(--text)}
.sidebar nav a.active{background:linear-gradient(90deg,var(--active),transparent);color:var(--text-strong);border-left-color:var(--accent)}
.sidebar .logout{margin:auto 20px 0}
.sidebar .logout button{width:100%}
.project-footer{color:var(--faint);font-size:12px;margin-top:28px;padding-top:14px;border-top:1px solid var(--border-soft);display:flex;align-items:center;gap:7px}
.project-footer .github-link{display:inline-flex;align-items:center;gap:4px;line-height:1}
.project-footer a{color:var(--muted)}
.project-footer a:hover{color:var(--link)}
.topbar{display:none}
.theme-btn{padding:5px 12px;font-size:12px;white-space:nowrap}
.topbar .theme-btn{margin-left:auto}
.side-theme{margin:auto 20px 10px}
.side-theme .theme-btn{width:100%}
.sidebar .logout{margin-top:0}
.login-theme{position:fixed;top:14px;right:14px}
.scrim{display:none}
main{margin-left:208px;padding:26px 30px 48px;max-width:1180px}
/* 卡片与统计 */
.card{background:linear-gradient(160deg,var(--panel),var(--bg));border:1px solid var(--border);border-radius:12px;padding:18px 20px;margin-bottom:16px}
.stats{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:14px;margin-bottom:16px;align-items:stretch}
.stat{background:linear-gradient(160deg,var(--panel),var(--bg));border:1px solid var(--border);border-radius:12px;padding:16px 18px;display:flex;flex-direction:column;min-height:148px}
.stat-top{display:flex;align-items:center;gap:10px}
.stat-icon{width:38px;height:38px;border-radius:10px;display:flex;align-items:center;justify-content:center;color:#fff;flex:none}
.stat-icon svg{width:20px;height:20px}
.stat-icon.blue{background:linear-gradient(145deg,#2f7bff,#1553c9)}
.stat-icon.purple{background:linear-gradient(145deg,#8b7cf0,#5a4bd1)}
.stat-icon.green{background:linear-gradient(145deg,#1fae6b,#0d7a4a)}
.stat-icon.amber{background:linear-gradient(145deg,#d99a2b,#a86e12)}
.stat-top .dot{margin-left:auto;margin-right:0}
.stat-deco{width:100%;height:30px;margin-top:2px}
.scan-bar{height:6px;border-radius:3px;background:var(--border-soft);margin:12px 0 2px;overflow:hidden}
.scan-bar span{display:block;height:100%;border-radius:3px;background:linear-gradient(90deg,#2f7bff,#35c4ff)}
.card-head{display:flex;align-items:center;gap:10px;margin-bottom:14px}
.card-head h2{margin:0}
.head-icon{width:32px;height:32px;border-radius:9px;display:flex;align-items:center;justify-content:center;color:#fff;background:linear-gradient(145deg,#2f7bff,#1553c9);flex:none}
.head-icon svg{width:18px;height:18px}
.pill{margin-left:auto;display:inline-flex;align-items:center;gap:2px;font-size:12px;color:#3fd68a;background:rgba(31,174,107,.14);border:1px solid rgba(31,174,107,.35);padding:3px 10px;border-radius:999px}
.stat-label{color:var(--text);font-size:14px;font-weight:600}
.stat-label .dot{margin-right:0;flex:none}
.stat-value{font-size:36px;line-height:1.15;font-weight:700;color:var(--text-strong);margin:10px 0 4px;font-variant-numeric:tabular-nums;white-space:nowrap}
.stat-unit{font-size:13px;font-weight:500;color:var(--muted);margin-left:5px}
.stat-sub{color:var(--muted2);font-size:12px;margin-top:auto;padding-top:8px;border-top:1px solid var(--border-soft);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
.dashboard-stack{display:grid;grid-template-columns:1fr;gap:16px}
.dashboard-stack .card{margin-bottom:0;width:100%}
.dot{display:inline-block;width:8px;height:8px;border-radius:50%;margin-right:6px;vertical-align:1px}
.dot-ok{background:#3fb96b}.dot-bad{background:#d9534f}.dot-idle{background:var(--faint)}
/* 表格与列表 */
table.kv{border-collapse:collapse;width:100%;table-layout:fixed}
table.kv th{width:84px}
table.kv th{text-align:left;padding:6px 16px 6px 0;color:var(--muted);font-weight:500;vertical-align:top;white-space:nowrap}
table.kv td{padding:6px 0;word-break:break-all}
.table-wrap{overflow-x:auto}
table.list{width:100%;border-collapse:collapse;font-size:13px;min-width:640px}
table.list th{text-align:left;padding:8px 10px;color:var(--muted);font-weight:500;border-bottom:1px solid var(--border);white-space:nowrap}
table.list td{padding:9px 10px;border-bottom:1px solid var(--border-soft);vertical-align:middle}
table.list tr.edit-row td{padding:4px 10px 10px;border-bottom:1px solid var(--border)}
.exit-name{color:var(--text-strong)}
.row-actions{white-space:nowrap}
.push-list{list-style:none;margin:0;padding:0}
.push-list li{display:flex;justify-content:space-between;gap:14px;padding:9px 0;border-bottom:1px solid var(--border-soft)}
.push-list li:last-child{border-bottom:none}
.push-main{min-width:0}
.push-summary{color:var(--muted);font-size:12px;margin-top:2px;word-break:break-all}
.push-time{color:var(--muted2);font-size:12px;white-space:nowrap;padding-top:2px}
/* 表单 */
.form-grid{display:grid;grid-template-columns:1fr 1fr;gap:4px 22px}
label{display:block;margin:8px 0;font-size:13px;color:var(--label)}
label.check{display:flex;align-items:center;gap:8px;padding-top:22px}
input,select{width:100%;padding:8px 10px;margin-top:5px;background:var(--bg);border:1px solid var(--input-border);border-radius:6px;color:var(--text-head);font-size:13px}
input:focus,select:focus{outline:none;border-color:var(--focus)}
label.check input{width:auto;margin:0;accent-color:var(--focus)}
button{padding:7px 16px;border:1px solid var(--input-border);background:var(--btn);color:var(--text);border-radius:6px;cursor:pointer;font-size:13px}
button:hover{background:var(--btn-hover)}
button.primary{background:var(--primary);border-color:var(--primary-border);color:var(--primary-text)}
button.primary:hover{background:var(--primary-hover)}
button.danger{color:var(--err)}
button.block{width:100%;margin-top:14px;padding:10px}
form.inline{display:inline-block;margin-right:6px}
.actions{margin:12px 0 2px;display:flex;gap:8px;flex-wrap:wrap}
.actions-right{justify-content:flex-end}
.flash{background:var(--hover);border:1px solid var(--input-border);border-left:3px solid var(--focus);padding:10px 14px;border-radius:6px;margin:0 0 16px}
button:disabled{opacity:.45;cursor:not-allowed}
.token-actions{align-items:center}
.token-warn{border-left-color:var(--err);margin:12px 0 0}
.token-once{border:1px solid var(--primary-border);background:var(--hover);border-radius:8px;padding:12px 14px;margin:12px 0}
.token-once p{margin:0 0 10px}
.token-row{display:flex;gap:8px}
.token-row input{margin-top:0;min-width:0;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
.token-row button{flex:none}
h3{font-size:13px;margin:18px 0 4px;font-weight:600;color:var(--text-head)}
.proxy-switch{margin-bottom:14px}.proxy-switch .muted{display:block;margin-top:6px}
.switch{display:flex;align-items:center;gap:10px;margin:0;cursor:pointer;color:var(--text-strong);font-size:14px}.switch-row{justify-content:space-between;padding:14px 2px;border-bottom:1px solid var(--border-soft);grid-column:1/-1}.switch-row .track{margin-left:auto}
.switch input{display:none}
.switch .track{width:44px;height:24px;border-radius:12px;background:var(--switch-track);position:relative;transition:background .15s;flex:none}
.switch .track::after{content:"";position:absolute;top:3px;left:3px;width:18px;height:18px;border-radius:50%;background:var(--switch-knob);transition:left .15s,background .15s}
.switch input:checked + .track{background:#2c5c40}
.switch input:checked + .track::after{left:23px;background:#3fb96b}
.exits-off{opacity:.45}.exit-cards{display:flex;flex-direction:column;gap:12px}.exit-card{border:1px solid var(--border);border-radius:14px;padding:16px 18px}.exit-head{display:flex;align-items:center;gap:4px;margin-bottom:8px}.exit-head .exit-name{font-size:16px;font-weight:600;color:var(--text-strong)}.exit-foot{display:flex;justify-content:space-between;align-items:center;gap:12px;flex-wrap:wrap;margin-top:8px}
details summary{cursor:pointer;color:var(--muted);font-size:12px;padding:2px 0}
/* 运行日志 */
.log-head{display:flex;align-items:center;gap:14px;flex-wrap:wrap;margin-bottom:12px}
.log-head h2{margin:0}
.log-auto{display:flex;align-items:center;gap:6px;margin:0;font-size:13px;color:var(--label)}
.log-auto input{width:auto;margin:0;accent-color:var(--focus)}
.logbox{background:var(--log-bg);border:1px solid var(--border);border-radius:6px;padding:12px 14px;margin:0;max-height:480px;overflow:auto;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:12px;line-height:1.55;color:var(--log-text);white-space:pre-wrap;word-break:break-all}
/* 登录 */
.login-page{display:flex;align-items:center;justify-content:center;min-height:100vh;padding:16px}
.login-wrap{width:100%;max-width:360px}
.login-card{background:var(--panel);border:1px solid var(--border);border-radius:8px;padding:28px;width:100%}
.login-wrap .project-footer{margin-top:14px;padding-top:0;border-top:none;justify-content:center}
/* 手机端 */
@media (max-width:820px){
  .topbar{display:flex;align-items:center;gap:12px;position:fixed;inset:0 0 auto 0;height:50px;background:var(--sidebar);border-bottom:1px solid var(--border);padding:0 14px;z-index:40}
  .topbar .brand{font-weight:700;color:var(--text-strong)}
  .burger{padding:5px 11px;font-size:15px}
  .sidebar{transform:translateX(-100%);transition:transform .2s}
  body.nav-open .sidebar{transform:none}
  body.nav-open .scrim{display:block;position:fixed;inset:0;background:rgba(0,0,0,.55);z-index:25}
  main{margin-left:0;padding:68px 14px 40px}
  .stats{grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:10px}
  .stat{padding:14px;min-height:132px}
  .stat-icon{width:32px;height:32px;border-radius:9px}
  .stat-value{font-size:27px;margin:8px 0 2px}
  .form-grid{grid-template-columns:1fr}
  label.check{padding-top:4px}
}
`
