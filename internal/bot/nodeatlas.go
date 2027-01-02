package bot

// 优惠实时推送：提取结果除 Telegram 外记入 feed 并立即推送给已连接的
// 接收方。接收方（如 NodeAtlas）填本站域名 + Token 后保持长连接
// GET /api/offers/stream?since=<seq>，本站提取后立刻通过该连接推送，
// 不用填接收方地址，也不是接收方定时拉取。同 source_id 按 payload
// 哈希去重，内容变化（回帖补推/编辑重推）更新 feed 并分配新 seq 再推。

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
	IPv4           *int   `json:"ipv4,omitempty"` // IPv4 数量，未知不发
	IPv6           *int   `json:"ipv6,omitempty"` // IPv6 数量（有 /64 等记 1），明确无发 0，未知不发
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
	extractTitle := post.Title
	if detail != nil {
		text = detail.Text
		if detail.FromReply {
			extractTitle = "" // 回帖补推只从回复提取，标题旧值不补齐
		}
	}
	if cp.BlockText == "" {
		extractKeywords(&cp, extractTitle, text)
	} else {
		// 多套餐单款：只从本块补齐，不拿全文别款字段凑
		extractKeywords(&cp, "", cp.BlockText)
	}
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
	if price == "" && cp.BlockText == "" {
		price, period, currency = parsePrice(extractPrice(extractTitle, text))
	}
	buyURL := strings.TrimSpace(cp.OrderURL)
	if !validHTTPURL(buyURL) || IsNonOrderLink(buyURL, "") {
		buyURL = guessOrderURL(detail) // BGP/LG 类不推给 NA 作购买链接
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
	ipv4Count := ipCount(cp.IPv4)
	ipv6Count := ipCount(cp.IPv6)
	if ipv6Count == nil && (hasIPv6Negation(cp.BlockText) || (cp.BlockText == "" && hasIPv6Negation(text))) {
		zero := 0
		ipv6Count = &zero // 明确无 IPv6：显式发 0 清掉接收方旧值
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
		IPv4:           ipv4Count,
		IPv6:           ipv6Count,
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

// buildNodeAtlasPayloads 多套餐时每款一条 payload：第一款 source_id 用
// 帖 ID（兼容已有记录），其余用 帖ID-序号，去重键区分配置，内容变化
// 各自更新。单套餐返回一条，与原来一致。
func buildNodeAtlasPayloads(post Post, info *OfferInfo, detail *Detail, publishedAt time.Time) []NodeAtlasPayload {
	if len(info.Plans) < 2 {
		return []NodeAtlasPayload{buildNodeAtlasPayloadAt(post, info, detail, publishedAt)}
	}
	var out []NodeAtlasPayload
	for i, plan := range info.Plans {
		cp := *plan
		cp.Merchant = info.Merchant
		cp.Title = info.Title
		cp.Promo = info.Promo
		if cp.Location == "" {
			cp.Location = info.Location
		}
		if cp.Virt == "" {
			cp.Virt = info.Virt
		}
		payload := buildNodeAtlasPayloadAt(post, &cp, detail, publishedAt)
		if i > 0 {
			payload.SourceID = post.ID + "-" + strconv.Itoa(i+1)
		}
		if strings.TrimSpace(plan.Name) != "" {
			payload.ProductName = strings.TrimSpace(plan.Name)
		}
		if plan.BlockText != "" {
			payload.RawText = truncateRunes(plan.BlockText, nodeAtlasRawTextLimit)
		}
		out = append(out, payload)
	}
	return out
}

// recordNodeAtlasOffers 把多套餐 payload 逐条记入 feed，任一新记/更新返回 true。
func recordNodeAtlasOffers(cfg *Config, state *State, payloads []NodeAtlasPayload) bool {
	changed := false
	for _, payload := range payloads {
		if recordNodeAtlasOffer(cfg, state, payload) {
			changed = true
		}
	}
	return changed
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
// offersAuthorized 校验 Token 设置的开关与请求头 Token。
func offersAuthorized(r *http.Request) bool {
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
	return cfg.NodeAtlasEnabled && want != "" && got != "" &&
		subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func handleOffersAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !offersAuthorized(r) {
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

// ---- 实时推送长连接（SSE） ----

var offerSubs = struct {
	mu   sync.Mutex
	next int
	ch   map[int]chan OfferRecord
}{ch: map[int]chan OfferRecord{}}

// broadcastOffer 把新记入 feed 的优惠立即推给所有已连接接收方。
// 非阻塞：慢接收方丢弃本次推送，靠重连时 since 补齐，不拖慢提取。
func broadcastOffer(rec OfferRecord) {
	offerSubs.mu.Lock()
	defer offerSubs.mu.Unlock()
	for _, ch := range offerSubs.ch {
		select {
		case ch <- rec:
		default:
		}
	}
}

func subscribeOffers() (int, chan OfferRecord) {
	offerSubs.mu.Lock()
	defer offerSubs.mu.Unlock()
	offerSubs.next++
	ch := make(chan OfferRecord, 64)
	offerSubs.ch[offerSubs.next] = ch
	return offerSubs.next, ch
}

func unsubscribeOffers(id int) {
	offerSubs.mu.Lock()
	defer offerSubs.mu.Unlock()
	delete(offerSubs.ch, id)
}

// handleOffersStream 实时推送接口：GET /api/offers/stream?since=<seq>
// 鉴权同 /api/offers。连接后先补推 seq 大于 since 的存量，随后每条
// 新提取优惠立即以 SSE event: offer 推送（data 为 payload 平铺 +
// seq/updated_at，id 为 seq）；15 秒心跳保活。接收方断线重连带上
// 最后 seq 即可补齐，不用定时拉取。
func handleOffersStream(w http.ResponseWriter, r *http.Request) {
	if !offersAuthorized(r) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	if last := strings.TrimSpace(r.Header.Get("Last-Event-ID")); last != "" {
		if n, err := strconv.ParseInt(last, 10, 64); err == nil && n > since {
			since = n
		}
	}
	subID, ch := subscribeOffers()
	defer unsubscribeOffers(subID)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	send := func(rec OfferRecord) bool {
		raw, err := json.Marshal(offerAPIItem{NodeAtlasPayload: rec.Payload, Seq: rec.Seq, UpdatedAt: rec.UpdatedAt})
		if err != nil {
			return true
		}
		if _, err := w.Write([]byte("id: " + strconv.FormatInt(rec.Seq, 10) + "\nevent: offer\ndata: " + string(raw) + "\n\n")); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	// 先补推存量（连接前已提取的），再进入实时推送。
	cursor := since
	records, _ := LoadState().OffersSince(cursor, 200)
	for _, rec := range records {
		if !send(rec) {
			return
		}
		cursor = rec.Seq
	}
	_, _ = w.Write([]byte(": connected\n\n"))
	flusher.Flush()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	// 兜底复查：engine 与 admin 若不在同一进程，广播到不了这里，
	// 每 5 秒查一次 feed 补推（仍是本站主动推，接收方不拉取）。
	fallback := time.NewTicker(5 * time.Second)
	defer fallback.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case rec := <-ch:
			if rec.Seq <= cursor {
				continue
			}
			if !send(rec) {
				return
			}
			cursor = rec.Seq
		case <-fallback.C:
			records, _ := LoadState().OffersSince(cursor, 200)
			for _, rec := range records {
				if !send(rec) {
					return
				}
				cursor = rec.Seq
			}
		case <-heartbeat.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
