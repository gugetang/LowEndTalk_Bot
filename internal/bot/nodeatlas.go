package bot

// 优惠 API：提取结果除 Telegram 外记入 feed，接收方（如 NodeAtlas）
// 填本站域名 + Token 主动拉取 GET /api/offers?since=<seq>。
// 本站不填接收方地址、不主动推送。同 source_id 按 payload 哈希去重，
// 内容变化（回帖补推/编辑重推）更新 feed 并分配新 seq。

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// NodeAtlasPayload 是推给 NodeAtlas 的一条优惠。缺失字段留空字符串。
type NodeAtlasPayload struct {
	Source         string `json:"source"` // 发送站名，固定 LowEndTalk
	SourceID       string `json:"source_id"`
	Title          string `json:"title"`
	Merchant       string `json:"merchant"`
	ProductName    string `json:"product_name"`
	CPU            string `json:"cpu"`
	Memory         string `json:"memory"`
	Disk           string `json:"disk"`
	Bandwidth      string `json:"bandwidth"`
	Traffic        string `json:"traffic"`
	Location       string `json:"location"`
	Price          string `json:"price"`        // 金额（不带货币符号），如 "12.99"
	PricePeriod    string `json:"price_period"` // month / quarter / year / week / day，缺失留空
	Currency       string `json:"currency"`     // USD / EUR / GBP / CNY，缺失留空
	Coupon         string `json:"coupon"`
	BuyURL         string `json:"buy_url"`
	SourceURL      string `json:"source_url"`
	Virtualization string `json:"virtualization"`
	RawText        string `json:"raw_text"`
	PublishedAt    string `json:"published_at"` // RFC3339，缺失留空
}

const nodeAtlasRawTextLimit = 4000 // raw_text 字符上限，避免待推队列撑大 state.json

// buildNodeAtlasPayload 从提取结果映射 payload。AI 模式缺失的结构化字段
// 用关键词提取从正文补齐（只补副本，不影响 Telegram 推送内容）。
func buildNodeAtlasPayload(post Post, info *OfferInfo, detail *Detail) NodeAtlasPayload {
	return buildNodeAtlasPayloadAt(post, info, detail, time.Time{})
}

// buildNodeAtlasPayloadAt 同 buildNodeAtlasPayload，publishedAt 非零时用作
// 发布时间（回帖补推更新保留首帖发布时间）。
func buildNodeAtlasPayloadAt(post Post, info *OfferInfo, detail *Detail, publishedAt time.Time) NodeAtlasPayload {
	cp := *info
	aiPlan := strings.TrimSpace(cp.Plan)
	text := ""
	if detail != nil {
		text = detail.Text
	}
	extractKeywords(&cp, post.Title, text)
	if strings.TrimSpace(cp.Merchant) == "" {
		author := post.Author
		if author == "" && detail != nil {
			author = detail.Author
		}
		cp.Merchant = extractMerchant(post.Title, author)
	}
	title := post.Title
	if strings.TrimSpace(cp.Title) != "" {
		title = cp.Title
	}
	product := aiPlan
	if product == "" {
		var parts []string
		for _, v := range []string{cp.CPU, cp.RAM, cp.Disk} {
			if strings.TrimSpace(v) != "" {
				parts = append(parts, strings.TrimSpace(v))
			}
		}
		product = strings.Join(parts, " / ")
	}
	if product == "" {
		product = strings.TrimSpace(cp.Plan) // 关键词提取的套餐配置行兜底
	}
	bandwidth, traffic := splitNetwork(cp.Network)
	price, period, currency := parsePrice(cp.Price)
	if price == "" {
		price, period, currency = parsePrice(extractPrice(post.Title, text))
	}
	buyURL := strings.TrimSpace(cp.OrderURL)
	if !validHTTPURL(buyURL) {
		buyURL = guessOrderURL(detail)
	}
	published := publishedAt
	if published.IsZero() && detail != nil {
		published = detail.PostedAt
	}
	if published.IsZero() {
		published = post.PostedAt
	}
	publishedStr := ""
	if !published.IsZero() {
		publishedStr = published.UTC().Format(time.RFC3339)
	}
	return NodeAtlasPayload{
		Source:         "LowEndTalk",
		SourceID:       post.ID,
		Title:          strings.TrimSpace(title),
		Merchant:       strings.TrimSpace(cp.Merchant),
		ProductName:    product,
		CPU:            strings.TrimSpace(cp.CPU),
		Memory:         strings.TrimSpace(cp.RAM),
		Disk:           strings.TrimSpace(cp.Disk),
		Bandwidth:      bandwidth,
		Traffic:        traffic,
		Location:       strings.TrimSpace(cp.Location),
		Price:          price,
		PricePeriod:    period,
		Currency:       currency,
		Coupon:         strings.TrimSpace(cp.Coupon),
		BuyURL:         buyURL,
		SourceURL:      post.URL,
		Virtualization: strings.TrimSpace(cp.Virt),
		RawText:        truncateRunes(text, nodeAtlasRawTextLimit),
		PublishedAt:    publishedStr,
	}
}

var (
	naTrafficAmountRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(TB|GB)\b`)
	naPriceSymbolRe   = regexp.MustCompile(`([$€£¥])\s?(\d+(?:\.\d{1,2})?)`)
	naPriceCodeRe     = regexp.MustCompile(`(?i)\b(USD|EUR|GBP|CNY|RMB)\s?(\d+(?:\.\d{1,2})?)`)
	naPriceSuffixRe   = regexp.MustCompile(`(?i)(\d+(?:\.\d{1,2})?)\s*(€|USD\b|EUR\b|GBP\b|CNY\b|RMB\b)`)
)

// splitNetwork 把提取的网络字段（如 "2 Gbps 不限流量"、"1 Gbps · 5 TB 流量"）
// 拆成带宽与流量；拆不出时整段按语义归入一侧，不丢信息。
func splitNetwork(network string) (bandwidth, traffic string) {
	network = strings.TrimSpace(network)
	if network == "" {
		return "", ""
	}
	if m := bandwidthRe.FindStringSubmatch(network); m != nil {
		unit := "Mbps"
		if strings.EqualFold(m[2], "gbps") {
			unit = "Gbps"
		}
		bandwidth = m[1] + " " + unit
	}
	switch {
	case unmeteredRe.MatchString(network) || strings.Contains(network, "不限流量"):
		traffic = "不限流量"
	default:
		if m := trafficRe.FindStringSubmatch(network); m != nil {
			traffic = m[1] + " " + strings.ToUpper(m[2])
		} else if m := naTrafficAmountRe.FindStringSubmatch(network); m != nil {
			traffic = m[1] + " " + strings.ToUpper(m[2])
		}
	}
	if bandwidth == "" && traffic == "" {
		lower := strings.ToLower(network)
		if strings.Contains(network, "流量") || strings.Contains(lower, "traffic") ||
			strings.Contains(lower, "unmetered") || strings.Contains(lower, "unlimited") {
			return "", network
		}
		return network, ""
	}
	return bandwidth, traffic
}

// parsePrice 从价格文本（如 "$12/年"、"$4.99/mo"、"€10/year"、"USD 12/month"）
// 解析金额、周期与货币。解析不出金额时三项全空。
func parsePrice(s string) (amount, period, currency string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", ""
	}
	if m := naPriceSymbolRe.FindStringSubmatch(s); m != nil {
		currency = map[string]string{"$": "USD", "€": "EUR", "£": "GBP", "¥": "CNY"}[m[1]]
		amount = m[2]
	} else if m := naPriceCodeRe.FindStringSubmatch(s); m != nil {
		currency = strings.ToUpper(m[1])
		amount = m[2]
	} else if m := naPriceSuffixRe.FindStringSubmatch(s); m != nil {
		amount = m[1]
		if m[2] == "€" {
			currency = "EUR"
		} else {
			currency = strings.ToUpper(m[2])
		}
	} else {
		return "", "", ""
	}
	if currency == "RMB" {
		currency = "CNY"
	}
	if f, err := strconv.ParseFloat(amount, 64); err == nil {
		amount = strconv.FormatFloat(f, 'f', -1, 64)
	}
	lower := strings.ToLower(s)
	switch {
	case strings.Contains(s, "季") || strings.Contains(lower, "quarter") || strings.Contains(lower, "qtr"):
		period = "quarter"
	case strings.Contains(s, "年") || strings.Contains(lower, "year") ||
		strings.Contains(lower, "/yr") || strings.Contains(lower, "annum"):
		period = "year"
	case strings.Contains(s, "月") || strings.Contains(lower, "month") ||
		strings.Contains(lower, "/mo"):
		period = "month"
	case strings.Contains(s, "周") || strings.Contains(lower, "week"):
		period = "week"
	case strings.Contains(s, "天") || strings.Contains(s, "日") || strings.Contains(lower, "day"):
		period = "day"
	}
	return amount, period, currency
}

// nodeAtlasHash 计算 payload 内容哈希（去重判断用）。
func nodeAtlasHash(payload NodeAtlasPayload) string {
	raw, _ := json.Marshal(payload)
	return ContentHash(string(raw))
}

// recordNodeAtlasOffer 把一条优惠记入 API feed（开关关不记）。
// 返回是否新记/更新；不影响 Telegram 推送结果。
func recordNodeAtlasOffer(cfg *Config, state *State, payload NodeAtlasPayload) bool {
	if !cfg.NodeAtlasEnabled || payload.SourceID == "" {
		return false
	}
	if payload.Source == "" {
		payload.Source = "LowEndTalk"
	}
	if state.RecordOffer(payload) {
		log.Printf("优惠已记入 API feed source_id=%s: %s", payload.SourceID, payload.Title)
		return true
	}
	return false
}

// offerAPIItem 是 /api/offers 的一条：payload 字段平铺 + seq/updated_at。
type offerAPIItem struct {
	NodeAtlasPayload
	Seq       int64  `json:"seq"`
	UpdatedAt string `json:"updated_at"`
}

// handleOffersAPI 优惠拉取接口：GET /api/offers?since=<seq>&limit=100
// 鉴权：Token 设置里的 Token，请求头 X-Ingest-Token /
// X-Webhook-Token / Authorization: Bearer。开关关或未设 Token 一律 401。
// 响应 {items:[...], next_cursor, total_seq}，接收方存 next_cursor 增量拉。
func handleOffersAPI(w http.ResponseWriter, r *http.Request) {
	cfg := LoadConfig()
	want := strings.TrimSpace(cfg.NodeAtlasToken)
	got := strings.TrimSpace(r.Header.Get("X-Ingest-Token"))
	if got == "" {
		got = strings.TrimSpace(r.Header.Get("X-Webhook-Token"))
	}
	if got == "" {
		if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			got = strings.TrimSpace(auth[7:])
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if !cfg.NodeAtlasEnabled || want == "" || got == "" ||
		subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	state := LoadState()
	records, maxSeq := state.OffersSince(since, limit)
	items := make([]offerAPIItem, 0, len(records))
	next := since
	for _, rec := range records {
		items = append(items, offerAPIItem{NodeAtlasPayload: rec.Payload, Seq: rec.Seq, UpdatedAt: rec.UpdatedAt})
		if rec.Seq > next {
			next = rec.Seq
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"items": items, "next_cursor": next, "total_seq": maxSeq,
	})
}
