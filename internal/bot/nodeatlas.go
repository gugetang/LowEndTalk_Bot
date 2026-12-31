package bot

// NodeAtlas 推送：提取结果除 Telegram 外再推一份到 NodeAtlas
// POST {NODEATLAS_URL}/api/ingest/let（header X-Ingest-Token）。
// 直连不走扫描出口（同机/内网地址经代理反而不可达）。
// 推送失败即时重试后入持久化待推队列，每轮扫描补推；
// 不影响 Telegram 推送结果。已推 source_id 按 payload 哈希去重持久化，
// 内容变化（回帖补推/编辑重推）时同 source_id 再推更新。

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// NodeAtlasPayload 是推给 NodeAtlas 的一条优惠。缺失字段留空字符串。
type NodeAtlasPayload struct {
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

// nodeAtlasConfigured 判断是否已具备推送条件（开关开且地址/Token 齐全）。
func nodeAtlasConfigured(cfg *Config) bool {
	return cfg.NodeAtlasEnabled &&
		strings.TrimSpace(cfg.NodeAtlasURL) != "" &&
		strings.TrimSpace(cfg.NodeAtlasToken) != ""
}

// nodeAtlasEndpoint 拼 ingest 地址；配置已含完整路径时不重复拼。
func nodeAtlasEndpoint(rawURL string) string {
	u := strings.TrimSuffix(strings.TrimSpace(rawURL), "/")
	if strings.HasSuffix(u, "/api/ingest/let") {
		return u
	}
	return u + "/api/ingest/let"
}

// nodeAtlasHTTPClient 直连客户端：Proxy 置 nil 忽略环境代理变量，
// 同机/内网 NodeAtlas 地址不经扫描出口。
var nodeAtlasHTTPClient = &http.Client{
	Timeout:   5 * time.Second,
	Transport: &http.Transport{Proxy: nil},
}

// nodeAtlasRetryDelays 即时重试间隔（首次失败后依次等待重试），测试可改小。
var nodeAtlasRetryDelays = []time.Duration{500 * time.Millisecond, 1500 * time.Millisecond}

// pushNodeAtlasOnce 单次 POST 推送，非 2xx 或网络错误返回 error。
func pushNodeAtlasOnce(ctx context.Context, cfg *Config, payload NodeAtlasPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		nodeAtlasEndpoint(cfg.NodeAtlasURL), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ingest-Token", strings.TrimSpace(cfg.NodeAtlasToken))
	resp, err := nodeAtlasHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(respBody))
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return fmt.Errorf("NodeAtlas HTTP %d: %s", resp.StatusCode, snippet)
	}
	return nil
}

// deliverNodeAtlas 推送一条 payload：开关关直接跳过；同内容已推过跳过；
// 未配置 Token/地址或重试后仍失败时入待推队列。返回是否本轮推送成功。
// 任何失败只记日志与入队，不影响 Telegram 推送结果。
func deliverNodeAtlas(ctx context.Context, cfg *Config, state *State, payload NodeAtlasPayload) bool {
	if !cfg.NodeAtlasEnabled || payload.SourceID == "" {
		return false
	}
	hash := nodeAtlasHash(payload)
	if state.NodeAtlasHashOf(payload.SourceID) == hash {
		state.DropNodeAtlasPending(payload.SourceID)
		log.Printf("NodeAtlas 跳过重复推送 source_id=%s（同内容已推）", payload.SourceID)
		return false
	}
	if !nodeAtlasConfigured(cfg) {
		state.QueueNodeAtlas(payload, "未配置 NodeAtlas 地址/Token")
		log.Printf("NodeAtlas 未配置地址/Token，source_id=%s 已加入待推送队列（配置后自动补推）", payload.SourceID)
		return false
	}
	var err error
	for attempt := 0; ; attempt++ {
		if err = pushNodeAtlasOnce(ctx, cfg, payload); err == nil {
			state.MarkNodeAtlasPushed(payload.SourceID, hash)
			log.Printf("已推送 NodeAtlas source_id=%s: %s", payload.SourceID, payload.Title)
			return true
		}
		if attempt >= len(nodeAtlasRetryDelays) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(nodeAtlasRetryDelays[attempt]):
		}
		if ctx.Err() != nil {
			break
		}
	}
	state.QueueNodeAtlas(payload, err.Error())
	log.Printf("NodeAtlas 推送失败 source_id=%s（已重试 %d 次，入待推队列下轮补推）: %v",
		payload.SourceID, len(nodeAtlasRetryDelays), err)
	return false
}

const (
	nodeAtlasFlushLimit   = 50                 // 每轮最多补推条数
	nodeAtlasPendingTTL   = 7 * 24 * time.Hour // 待推超过此年龄丢弃
	nodeAtlasFlushTimeout = 30 * time.Second   // 单轮补推总时长上限
)

// flushNodeAtlasPending 补推待推队列（旧的先推），返回本轮成功条数。
// 未配置时直接返回（队列保留，配置后自动补推）；连续失败 3 次提前停，
// 避免 NodeAtlas 不可达时拖慢扫描轮次。
func flushNodeAtlasPending(ctx context.Context, cfg *Config, state *State) int {
	if !nodeAtlasConfigured(cfg) {
		return 0
	}
	pending := state.NodeAtlasPendingList()
	if len(pending) == 0 {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, nodeAtlasFlushTimeout)
	defer cancel()
	pushed, consecutiveFails := 0, 0
	for i, item := range pending {
		if i >= nodeAtlasFlushLimit || ctx.Err() != nil {
			break
		}
		payload := item.Payload
		if queuedAt, err := time.Parse(time.RFC3339, item.QueuedAt); err == nil &&
			time.Since(queuedAt) > nodeAtlasPendingTTL {
			state.DropNodeAtlasPending(payload.SourceID)
			log.Printf("NodeAtlas 待推过期丢弃 source_id=%s（入队 %s）", payload.SourceID, item.QueuedAt)
			continue
		}
		hash := nodeAtlasHash(payload)
		if state.NodeAtlasHashOf(payload.SourceID) == hash {
			state.DropNodeAtlasPending(payload.SourceID)
			continue
		}
		if err := pushNodeAtlasOnce(ctx, cfg, payload); err != nil {
			consecutiveFails++
			state.RecordNodeAtlasAttempt(payload.SourceID, err.Error())
			log.Printf("NodeAtlas 补推失败 source_id=%s: %v", payload.SourceID, err)
			if consecutiveFails >= 3 {
				log.Printf("NodeAtlas 补推连续失败 %d 次，本轮停止补推（剩余 %d 条下轮再试）",
					consecutiveFails, len(pending)-i-1)
				break
			}
			continue
		}
		consecutiveFails = 0
		state.MarkNodeAtlasPushed(payload.SourceID, hash)
		pushed++
		log.Printf("已补推 NodeAtlas source_id=%s: %s", payload.SourceID, payload.Title)
	}
	return pushed
}
