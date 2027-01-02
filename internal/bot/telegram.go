package bot

// Telegram 推送：HTML 格式、隐藏链接、转义与防自动跳转处理。
//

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

// FormatMessage 把帖子与提取结果格式化为 Telegram HTML 消息。
// 只推标题、商家、套餐配置、价格、优惠码、购买/帖子链接，
// 不带正文摘要与附加说明。「购买链接」「帖子链接」为隐藏链接。
func FormatMessage(post Post, info *OfferInfo) string {
	title := post.Title
	if strings.TrimSpace(info.Title) != "" {
		title = info.Title // translate 模式的中文标题
	}
	var b strings.Builder
	b.WriteString("🔥 <b>" + escapeText(title) + "</b>")
	if strings.TrimSpace(info.Merchant) != "" {
		b.WriteString("\n商家：" + escapeText(info.Merchant))
	}
	if strings.TrimSpace(info.Promo) != "" {
		b.WriteString("\n活动：" + escapeText(info.Promo))
	}
	if len(info.Plans) >= 2 {
		// 多套餐：一条消息内分段列全部配置，每款独立价格/优惠码/购买链接
		for i, plan := range info.Plans {
			b.WriteString(fmt.Sprintf("\n\n【套餐%d】", i+1))
			if strings.TrimSpace(plan.Name) != "" {
				b.WriteString("<b>" + escapeText(strings.TrimSpace(plan.Name)) + "</b>")
			}
			writePlanFields(&b, plan)
			if validHTTPURL(plan.OrderURL) {
				b.WriteString(fmt.Sprintf("\n🛒 <a href=\"%s\">购买链接</a>",
					html.EscapeString(strings.TrimSpace(plan.OrderURL))))
			}
		}
		if validHTTPURL(post.URL) {
			b.WriteString(fmt.Sprintf("\n\n📄 <a href=\"%s\">帖子链接</a>",
				html.EscapeString(post.URL)))
		}
		return b.String()
	}
	writePlanFields(&b, info)
	var links []string
	if validHTTPURL(info.OrderURL) {
		links = append(links, fmt.Sprintf(`🛒 <a href="%s">购买链接</a>`,
			html.EscapeString(strings.TrimSpace(info.OrderURL))))
	}
	if validHTTPURL(post.URL) {
		links = append(links, fmt.Sprintf(`📄 <a href="%s">帖子链接</a>`,
			html.EscapeString(post.URL)))
	}
	if len(links) > 0 {
		b.WriteString("\n" + strings.Join(links, " · "))
	}
	return b.String()
}

// writePlanFields 写一款套餐的配置/价格/优惠码行，一行一个字段，提取到才显示。
func writePlanFields(b *strings.Builder, info *OfferInfo) {
	fields := []struct{ label, value string }{
		{"CPU", info.CPU},
		{"内存", info.RAM},
		{"存储", info.Disk},
		{"网络", info.Network},
		{"虚拟化", info.Virt},
		{"IPv4", info.IPv4},
		{"IPv6", info.IPv6},
		{"地点", info.Location},
	}
	shown := false
	for _, f := range fields {
		if strings.TrimSpace(f.value) != "" {
			b.WriteString("\n" + f.label + "：" + escapeText(f.value))
			shown = true
		}
	}
	if !shown && strings.TrimSpace(info.Plan) != "" {
		b.WriteString("\n套餐配置：" + escapeText(info.Plan))
	}
	if strings.TrimSpace(info.Price) != "" {
		b.WriteString("\n价格：" + escapeText(info.Price))
	}
	if strings.TrimSpace(info.Coupon) != "" {
		b.WriteString("\n优惠码：<code>" + escapeText(strings.TrimSpace(info.Coupon)) + "</code>")
	}
}

// SendTelegram 通过 Bot API sendMessage 推送，固定跟随扫描出口。
func SendTelegram(ctx context.Context, cfg *Config, em *ExitManager, text string) error {
	if cfg.TGBotToken == "" || cfg.TGChatID == "" {
		return fmt.Errorf("未配置 TG_BOT_TOKEN / TG_CHAT_ID")
	}
	return sendTelegramTo(ctx, cfg, em, cfg.TGBotToken, cfg.TGChatID, text)
}

func sendTelegramTo(ctx context.Context, cfg *Config, em *ExitManager, token, chatID, text string) error {
	// 多套餐消息可能超 Telegram 4096 上限：按行分片顺序发送
	for _, chunk := range splitTelegramChunks(text, 4000) {
		if err := sendTelegramChunk(ctx, cfg, em, token, chatID, chunk); err != nil {
			return err
		}
	}
	return nil
}

// splitTelegramChunks 按行把消息切成不超过 limit 字符的片（不拆行，
// 保证 HTML 标签不被截断）。
func splitTelegramChunks(text string, limit int) []string {
	if len([]rune(text)) <= limit {
		return []string{text}
	}
	var chunks []string
	var cur strings.Builder
	curLen := 0
	for _, line := range strings.Split(text, "\n") {
		lineLen := len([]rune(line)) + 1
		if curLen > 0 && curLen+lineLen > limit {
			chunks = append(chunks, cur.String())
			cur.Reset()
			curLen = 0
		}
		if curLen > 0 {
			cur.WriteString("\n")
		}
		cur.WriteString(line)
		curLen += lineLen
	}
	if cur.Len() > 0 {
		chunks = append(chunks, cur.String())
	}
	return chunks
}

func sendTelegramChunk(ctx context.Context, cfg *Config, em *ExitManager, token, chatID, text string) error {
	payload, _ := json.Marshal(map[string]any{
		"chat_id":                  chatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": cfg.TGDisableWebPreview,
	})
	apiURL := "https://api.telegram.org/bot" + token + "/sendMessage"
	cands := em.ProxyCandidates("follow", "") // 固定跟随扫描出口
	status, body, _, err := em.DoWithCandidates(cands, 30*time.Second, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		return req, nil
	})
	if err != nil {
		// 错误里可能带含 Token 的请求 URL，脱敏后再返回/展示。
		return fmt.Errorf("Telegram 请求失败: %s",
			strings.ReplaceAll(err.Error(), token, "***"))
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
