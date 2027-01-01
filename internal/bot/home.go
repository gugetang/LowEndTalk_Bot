package bot

// 公开首页：最新优惠列表 + 获取通知（填 Telegram ID + Bot Token 订阅私聊推送，不用登录）。

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Subscriber 是通过首页订阅通知的用户（用自己的 Bot Token 推送到自己的 Chat ID）。
type Subscriber struct {
	ChatID    string `json:"chat_id"`
	BotToken  string `json:"bot_token"`
	CreatedAt string `json:"created_at"`
	Enabled   bool   `json:"enabled"`
}

func (s *State) Subscribers() []Subscriber {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Subscriber(nil), s.data.Subscribers...)
}

// UpsertSubscriber 按 ChatID+BotToken 去重保存订阅。
func (s *State) UpsertSubscriber(sub Subscriber) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.Subscribers {
		if s.data.Subscribers[i].ChatID == sub.ChatID && s.data.Subscribers[i].BotToken == sub.BotToken {
			s.data.Subscribers[i].Enabled = true
			s.saveLocked()
			return
		}
	}
	s.data.Subscribers = append(s.data.Subscribers, sub)
	s.saveLocked()
}

func (s *State) RemoveSubscriber(chatID, token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.Subscribers {
		if s.data.Subscribers[i].ChatID == chatID && s.data.Subscribers[i].BotToken == token {
			s.data.Subscribers = append(s.data.Subscribers[:i], s.data.Subscribers[i+1:]...)
			s.saveLocked()
			return true
		}
	}
	return false
}

// pushToSubscribers 把同一条消息推给全部订阅用户，单个失败不影响其他人。
func pushToSubscribers(ctx context.Context, cfg *Config, em *ExitManager, state *State, text string) {
	for _, sub := range state.Subscribers() {
		if !sub.Enabled {
			continue
		}
		if err := sendTelegramTo(ctx, cfg, em, sub.BotToken, sub.ChatID, text); err != nil {
			log.Printf("订阅推送失败 chat=%s: %v", sub.ChatID, err)
		}
	}
}

var botTokenRe = regexp.MustCompile(`^\d+:[A-Za-z0-9_-]{20,}$`)

func handleSubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID string `json:"chat_id"`
		Token  string `json:"token"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	body.ChatID = strings.TrimSpace(body.ChatID)
	body.Token = strings.TrimSpace(body.Token)
	w.Header().Set("Content-Type", "application/json")
	if body.ChatID == "" || !botTokenRe.MatchString(body.Token) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "请填写 Telegram ID 和正确的 Bot Token"})
		return
	}
	cfg := LoadConfig()
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	// 先发一条确认消息验证 ID+Token 可用，成功才保存订阅。
	if err := sendTelegramTo(r.Context(), cfg, em, body.Token, body.ChatID,
		"✅ 订阅成功，新优惠将实时推送到这里。"); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "发送失败，请确认已给机器人发过消息且 ID/Token 正确"})
		return
	}
	LoadState().UpsertSubscriber(Subscriber{
		ChatID: body.ChatID, BotToken: body.Token,
		CreatedAt: time.Now().Format(time.RFC3339), Enabled: true,
	})
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ChatID string `json:"chat_id"`
		Token  string `json:"token"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	removed := LoadState().RemoveSubscriber(strings.TrimSpace(body.ChatID), strings.TrimSpace(body.Token))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": removed})
}

func handleHome(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	state := LoadState()
	eng := state.Engine()
	offers, _ := state.OffersSince(0, 200)
	today := time.Now().Format("2006-01-02")
	todayCount := 0
	for _, o := range offers {
		if strings.HasPrefix(o.UpdatedAt, today) {
			todayCount++
		}
	}
	enabled, healthy := 0, 0
	for _, e := range cfg.Exits {
		if e.Enabled {
			enabled++
			if h := state.HealthOf(e.ID); h != nil && h.OK {
				healthy++
			}
		}
	}
	exitText := "直连"
	if enabled > 0 {
		exitText = fmt.Sprintf("%d/%d 正常", healthy, enabled)
	}
	var cards strings.Builder
	for i := len(offers) - 1; i >= 0 && len(offers)-i <= 50; i-- {
		p := offers[i].Payload
		name := p.Merchant
		if name == "" {
			name = p.Title
		}
		spec := strings.Join(nonEmpty(p.CPU, p.Memory, p.Disk, p.Location), " · ")
		price := p.Price
		if p.Currency != "" && price != "" {
			price = p.Currency + " " + price
		}
		if p.PricePeriod != "" && price != "" {
			price += "/" + p.PricePeriod
		}
		tm := offers[i].UpdatedAt
		if len(tm) > 16 {
			tm = tm[5:16]
		}
		sub := name
		if price != "" {
			sub += " " + price
		}
		if spec != "" {
			sub += " · " + spec
		}
		title := p.Title
		if title == "" {
			title = name
		}
		cards.WriteString(fmt.Sprintf(
			`<div class="offer"><div><a href="%s" target="_blank" rel="noopener">%s</a><div class="muted">%s</div></div><div class="muted time">%s</div></div>`,
			html.EscapeString(p.SourceURL), html.EscapeString(title), html.EscapeString(sub),
			html.EscapeString(strings.Replace(tm, "T", " ", 1))))
	}
	if cards.Len() == 0 {
		cards.WriteString(`<p class="muted">暂无优惠，扫描到新帖后会显示在这里。</p>`)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	pill := map[string]string{"running": "运行中", "sleeping": "等待扫描", "blocked": "被拦截"}[eng.Status]
	if pill == "" {
		pill = eng.Status
	}
	rows := [][2]string{
		{"状态", eng.Status}, {"上次扫描", shortTime(eng.LastScanAt)},
		{"上次结果", eng.LastResult}, {"下次扫描", shortTime(eng.NextScanAt)},
		{"最近错误", eng.LastError}, {"扫描分类", strings.Join(cfg.Categories(), "，")},
		{"数据源", cfg.FeedModeNormalized()},
	}
	var kv strings.Builder
	for _, row := range rows {
		v := row[1]
		if v == "" {
			v = "-"
		}
		kv.WriteString("<div class=\"kv-row\"><span class=\"kv-key\">" + html.EscapeString(row[0]) +
			"</span><span>" + html.EscapeString(v) + "</span></div>")
	}
	fmt.Fprintf(w, homeHTML, todayCount, eng.TotalPushed, exitText, eng.NextScanAt,
		html.EscapeString(pill), kv.String(), cards.String())
}

func nonEmpty(vals ...string) []string {
	out := []string{}
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

const homeHTML = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>LowEndTalk_Bot · LET 优惠实时线报</title>
<style>
body{margin:0;font-family:-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;color:#0b1e3f;background:radial-gradient(600px 400px at 10%% 0%%,rgba(59,130,246,.25),transparent),radial-gradient(600px 400px at 90%% 0%%,rgba(124,58,237,.2),transparent),#eef3fd;min-height:100vh}
header{display:flex;align-items:center;gap:12px;margin:18px auto 0;max-width:980px;padding:16px 22px;background:rgba(255,255,255,.9);border:1px solid #dbe7fb;border-radius:20px;box-shadow:0 8px 24px rgba(37,99,235,.08)}
.logo{width:40px;height:40px;border-radius:50%%;background:#117ce9;color:#fff;display:flex;align-items:center;justify-content:center;font-size:22px}
header b{font-size:22px;flex:1}
.btn{border:1px solid #e0ebff;background:#fff;color:#021e58;border-radius:10px;padding:10px 22px;font-size:16px;cursor:pointer;text-decoration:none}
.btn.primary{background:#117ce9;color:#fff;border-color:#117ce9}
main{max-width:980px;margin:0 auto;padding:32px 20px}
h1{font-size:36px;margin:0 0 10px}
.muted{color:#829bb6}
.stats{display:grid;grid-template-columns:repeat(4,1fr);gap:16px;margin:28px 0}
.stat{background:#fff;border:1px solid #dbe7fb;border-radius:18px;padding:22px;box-shadow:0 8px 24px rgba(37,99,235,.07)}
.stat b{font-size:34px;display:block;margin-top:14px}.stat b small{font-size:15px;color:#829bb6;font-weight:400}.stat-head{display:flex;align-items:center;gap:10px;font-weight:600}.icon{width:38px;height:38px;border-radius:10px;color:#fff;display:inline-flex;align-items:center;justify-content:center;font-size:19px}.icon.blue{background:#2563eb}.icon.purple{background:#7c3aed}.icon.green{background:#059669}.icon.amber{background:#d97706}.dot{width:9px;height:9px;border-radius:50%%;background:#22c55e;margin-left:auto}.panel{background:#fff;border:1px solid #dbe7fb;border-radius:18px;padding:24px;margin-bottom:18px;box-shadow:0 8px 24px rgba(37,99,235,.07)}.pill{margin-left:auto;background:#dcfce7;color:#16a34a;border-radius:999px;padding:6px 16px;font-size:15px}.kv-row{display:flex;gap:16px;padding:7px 0;align-items:flex-start}.kv-key{background:#f1f6ff;color:#7d90ad;border-radius:9px;padding:3px 12px;min-width:76px;text-align:center;flex-shrink:0}.panel h2{display:flex;align-items:center;gap:10px;margin:0 0 14px;font-size:20px}.offer{border:0;border-bottom:1px solid #eef2f7;border-radius:0;padding:14px 0;margin:0}.offer a{color:#33506e;text-decoration:none;font-size:17px;line-height:1.5}.offer .time{white-space:nowrap;padding-top:4px}
.offer{display:flex;justify-content:space-between;gap:16px;background:#fff;border:1px solid #e0ebff;border-radius:14px;padding:18px 22px;margin-bottom:14px}
.offer b{font-size:20px}
.price{color:#117ce9;font-size:20px;text-align:right;white-space:nowrap}
footer{color:#829bb6;padding:24px;text-align:center}
.mask{position:fixed;inset:0;background:rgba(2,30,88,.45);display:none;align-items:center;justify-content:center}
.mask.open{display:flex}
.modal{background:#fff;border-radius:16px;padding:28px;width:min(480px,90vw)}
.modal h2{margin:0 0 18px}
.modal label{display:block;color:#829bb6;margin:14px 0 6px}
.modal input{width:100%%;box-sizing:border-box;padding:12px;border:1px solid #e0ebff;border-radius:8px;font-size:16px}
.modal .btn{width:100%%;margin-top:22px;padding:14px}
#subMsg{margin-top:12px;text-align:center}
@media(max-width:640px){.stats{grid-template-columns:repeat(2,1fr)}h1{font-size:28px}}
</style></head><body>
<header><div class="logo">L</div><b>LowEndTalk_Bot</b>
<button class="btn primary" onclick="document.getElementById('mask').classList.add('open')">获取通知</button>
<a class="btn" href="/login">登录</a></header>
<main>
<div class="stats">
<div class="stat"><div class="stat-head"><span class="icon blue">✈</span>今日推送</div><b>%d <small>条</small></b></div>
<div class="stat"><div class="stat-head"><span class="icon purple">▦</span>累计推送</div><b>%d <small>条</small></b></div>
<div class="stat"><div class="stat-head"><span class="icon green">◎</span>代理出口<span class="dot"></span></div><b>%s</b></div>
<div class="stat"><div class="stat-head"><span class="icon amber">◷</span>下次扫描<span class="dot"></span></div><b id="countdown">--:--</b></div>
</div>
<script>
const nextScan=Date.parse('%s');
setInterval(()=>{const el=document.getElementById('countdown');
  if(!nextScan){el.textContent='--:--';return}
  let s=Math.max(0,Math.round((nextScan-Date.now())/1000));
  el.textContent=String(Math.floor(s/60)).padStart(2,'0')+':'+String(s%%60).padStart(2,'0');
},1000);
</script>
<div class="panel"><h2><span class="icon blue">⚙</span> Engine 状态 <span class="pill">● %s</span></h2>%s</div>
<div class="panel"><h2><span class="icon blue">◷</span> 最近推送 <small class="muted">最新优惠</small></h2>
%s
</div>
</main>
<footer>© 2026 LowEndTalk_Bot</footer>
<div class="mask" id="mask" onclick="if(event.target===this)this.classList.remove('open')">
<div class="modal"><h2>获取通知</h2>
<label>Telegram ID</label><input id="chatId" placeholder="123456789">
<label>Bot Token</label><input id="botToken" placeholder="123456:ABC...">
<button class="btn primary" onclick="subscribe()">获取通知</button>
<div id="subMsg" class="muted"></div>
</div></div>
<script>
async function subscribe(){
  const msg=document.getElementById('subMsg');msg.textContent='发送确认消息中…';
  const r=await fetch('/api/subscribe',{method:'POST',headers:{'Content-Type':'application/json'},
    body:JSON.stringify({chat_id:document.getElementById('chatId').value.trim(),
      token:document.getElementById('botToken').value.trim()})});
  const d=await r.json().catch(()=>({}));
  msg.textContent=d.ok?'订阅成功，确认消息已发送到你的 Telegram':(d.error||'订阅失败');
}
</script></body></html>`
