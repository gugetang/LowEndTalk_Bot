package bot

// Telegram 推送：HTML 格式、隐藏链接、转义与防自动跳转处理。
// 作者：Alilang

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const zwsp = "\u200b" // 零宽字符，插入后 Telegram 不再自动识别链接

var (
	emailRe  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	ipv4Re   = regexp.MustCompile(`\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b`)
	domainRe = regexp.MustCompile(`\b(?:[A-Za-z0-9\-]+\.)+[A-Za-z]{2,}\b`)
	cidrRe   = regexp.MustCompile(`([0-9A-Fa-f:])/(\d{1,3})\b`)
	cidrRe2  = regexp.MustCompile(`(^|\s)/(\d{2,3})\b`)
)

// Neutralize 在域名/邮箱/IP/CIDR 段（如 /64）中插入零宽字符，
// 防止 Telegram 把正文里的地址自动变成可点击链接。
func Neutralize(text string) string {
	text = emailRe.ReplaceAllStringFunc(text, func(m string) string {
		m = strings.Replace(m, "@", "@"+zwsp, 1)
		return strings.ReplaceAll(m, ".", zwsp+".")
	})
	text = ipv4Re.ReplaceAllStringFunc(text, func(m string) string {
		return strings.ReplaceAll(m, ".", "."+zwsp)
	})
	text = domainRe.ReplaceAllStringFunc(text, func(m string) string {
		return strings.ReplaceAll(m, ".", zwsp+".")
	})
	text = cidrRe.ReplaceAllString(text, "$1/"+zwsp+"$2")
	text = cidrRe2.ReplaceAllString(text, "$1/"+zwsp+"$2")
	return text
}

// escapeText 先防自动跳转再做 HTML 转义。
func escapeText(text string) string {
	return html.EscapeString(Neutralize(text))
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// FormatMessage 把帖子与 AI 提取结果格式化为 Telegram HTML 消息。
// 「订购」「讨论原文」为隐藏链接（链接文字不暴露 URL）。
func FormatMessage(post Post, info *OfferInfo) string {
	summary := info.Summary
	for {
		msg := buildMessage(post, info, summary)
		if len([]rune(msg)) <= 4096 || summary == "" {
			return msg
		}
		// 超长时逐步截断摘要
		runes := []rune(summary)
		cut := len(runes) - 200
		if cut < 0 {
			cut = 0
		}
		summary = string(runes[:cut])
	}
}

func buildMessage(post Post, info *OfferInfo, summary string) string {
	title := post.Title
	if strings.TrimSpace(info.Title) != "" {
		title = info.Title // translate 模式的中文标题
	}
	var b strings.Builder
	b.WriteString("🔥 <b>" + escapeText(title) + "</b>\n")
	// 卡片分行：一行一个字段，提取到才显示
	fields := []struct{ label, value string }{
		{"CPU", info.CPU},
		{"内存", info.RAM},
		{"存储", info.Disk},
		{"网络", info.Network},
		{"虚拟化", info.Virt},
		{"IPv4", info.IPv4},
		{"地点", info.Location},
		{"附加", info.Extras},
	}
	shown := false
	for _, f := range fields {
		if strings.TrimSpace(f.value) != "" {
			b.WriteString("\n" + f.label + "：" + escapeText(f.value))
			shown = true
		}
	}
	if !shown && strings.TrimSpace(info.Plan) != "" {
		b.WriteString("\n套餐：" + escapeText(info.Plan))
	}
	if strings.TrimSpace(info.Price) != "" {
		b.WriteString("\n价格：" + escapeText(info.Price))
	}
	if strings.TrimSpace(info.Coupon) != "" {
		b.WriteString("\n优惠码：<code>" + escapeText(strings.TrimSpace(info.Coupon)) + "</code>")
	}
	var links []string
	if validHTTPURL(info.OrderURL) {
		links = append(links, fmt.Sprintf(`🛒 <a href="%s">订购</a>`,
			html.EscapeString(strings.TrimSpace(info.OrderURL))))
	}
	if validHTTPURL(post.URL) {
		links = append(links, fmt.Sprintf(`📄 <a href="%s">讨论原文</a>`,
			html.EscapeString(post.URL)))
	}
	if len(links) > 0 {
		b.WriteString("\n" + strings.Join(links, " · "))
	}
	// 正文摘要放最后并限长，避免刷屏
	if s := strings.TrimSpace(summary); s != "" {
		b.WriteString("\n\n" + escapeText(truncateRunes(s, 300)))
	}
	if strings.TrimSpace(info.Risk) != "" {
		b.WriteString("\n⚠️ 风险提示：" + escapeText(info.Risk))
	}
	return b.String()
}

// SendTelegram 通过 Bot API sendMessage 推送，出口方式由 TG_PROXY_MODE 决定。
func SendTelegram(ctx context.Context, cfg *Config, em *ExitManager, text string) error {
	if cfg.TGBotToken == "" || cfg.TGChatID == "" {
		return fmt.Errorf("未配置 TG_BOT_TOKEN / TG_CHAT_ID")
	}
	payload, _ := json.Marshal(map[string]any{
		"chat_id":                  cfg.TGChatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": cfg.TGDisableWebPreview,
	})
	apiURL := "https://api.telegram.org/bot" + cfg.TGBotToken + "/sendMessage"
	cands := em.ProxyCandidates(cfg.TGProxyMode, cfg.TGProxyID)
	status, body, _, err := em.DoWithCandidates(cands, 30*time.Second, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		return fmt.Errorf("Telegram 请求失败: %v", err)
	}
	var resp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(body, &resp)
	if status != http.StatusOK || !resp.OK {
		return fmt.Errorf("Telegram 推送失败 HTTP %d: %s", status, resp.Description)
	}
	return nil
}
