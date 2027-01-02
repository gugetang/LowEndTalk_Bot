package bot

// AI 提取：OpenAI 兼容接口，把帖子正文提取成中文线报结构化字段。
// 主模型失败依次尝试备用模型；全部失败或解析失败降级为纯文本摘要。
//

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// OfferInfo 是线报的结构化字段。
type OfferInfo struct {
	IsOffer  bool   `json:"is_offer"` // 是否为具体优惠帖（求助/讨论为 false）
	Merchant string `json:"merchant"`
	Name     string `json:"name"` // 套餐名（多套餐时每款一个）
	Plan     string `json:"plan"`
	CPU      string `json:"cpu"`
	RAM      string `json:"ram"`
	Disk     string `json:"disk"`
	Network  string `json:"network"`
	Virt     string `json:"virt"`
	IPv4     string `json:"ipv4"`
	IPv6     string `json:"ipv6"`
	Location string `json:"location"`
	Extras   string `json:"extras"` // 附加字段（DDoS/快照/付款等），逗号分隔
	Price    string `json:"price"`
	Coupon   string `json:"coupon"`
	Promo    string `json:"promo"` // 促销活动（黑色星期五/限时抢购等），没有则空
	OrderURL string `json:"order_url"`
	Risk     string `json:"risk"`
	Summary  string `json:"summary"`
	Title    string `json:"-"` // 翻译后的标题（translate 模式），空则用原标题
	Source   string `json:"-"` // ai / translate / fallback
	// Plans 多套餐列表：帖子有多个配置时每款一条（字段同 OfferInfo），
	// 顶层字段同步第一款；单套餐时为空，行为与原来一致。
	Plans     []*OfferInfo `json:"plans,omitempty"`
	BlockText string       `json:"-"` // 该款配置块原文（NodeAtlas raw_text 用）
}

const aiSystemPrompt = `你是一个 VPS 优惠线报编辑。根据用户给出的 LowEndTalk Offers 帖子标题、正文和链接，提取关键信息并输出中文线报。
只输出一个 JSON 对象，不要输出任何其它文字，字段如下：
{
  "is_offer": true 或 false。帖子是商家发布的具体套餐优惠（有套餐/价格/订购方式）填 true；求助帖（求推荐、looking for）、讨论帖、公告、无具体优惠的帖子填 false，其余字段可留空,
  "merchant": "商家名称",
  "cpu": "CPU（核数+型号，如 1 vCore AMD EPYC），没有则空",
  "ram": "内存（如 2 GB），没有则空",
  "disk": "存储（如 20 GB NVMe），没有则空",
  "network": "网络（带宽/流量，如 2 Gbps 不限流量），没有则空",
  "virt": "虚拟化（KVM/OpenVZ 等），没有则空",
  "ipv4": "IPv4 数量（如 1个），没有则空",
  "ipv6": "IPv6（如 /64 / 1个 / 有），明确无 IPv6 或没写则空",
  "location": "地点（中文，如 法国 / 加拿大），没有则空",
  "plan": "套餐配置一句话（兜底）",
  "price": "价格与周期（如 $12/年），含原价与折后价",
  "coupon": "优惠码，没有则为空字符串",
  "promo": "促销活动（如 黑色星期五 / 网络星期一 / 限时抢购 / 圣诞促销），没有则为空字符串",
  "order_url": "购买链接，从正文链接中选最像订购页的一个，没有则为空字符串",
  "plans": [{"name": "套餐名", "cpu": "", "ram": "", "disk": "", "network": "", "virt": "", "ipv4": "", "ipv6": "", "location": "", "plan": "", "price": "", "coupon": "", "order_url": ""}]
}
帖子有多个套餐配置时，plans 必须列出全部套餐，每款独立的配置/价格/优惠码/购买链接（链接按套餐就近匹配），不要只提取一款，也不要把多款字段混在一起；顶层字段填第一款。只有一个套餐时 plans 只放一款或留空数组。
只提取商家、套餐配置、价格、优惠码、促销活动、购买链接，不要摘要和其它说明。所有字段用中文（专有名词可保留英文）。信息缺失的字段填空字符串，不要编造。`

// ExtractOffer 按提取方式提取线报：
// auto（默认）自动链：配了 AI Key 且提取成功用 AI，没有/失败谷歌翻译，
// 翻译也失败最后原文纯文本；ai 仅 AI（失败降级纯文本）；
// translate 仅谷歌翻译；none 仅原文纯文本。
func ExtractOffer(ctx context.Context, cfg *Config, em *ExitManager, post Post, detail *Detail) *OfferInfo {
	switch cfg.ExtractModeNormalized() {
	case "none":
		return fallbackInfo(post, detail)
	case "translate":
		return translateInfo(ctx, em, post, detail)
	case "ai":
		info, _ := extractAI(ctx, cfg, em, post, detail)
		return info
	default: // auto
		if cfg.AIAPIKey != "" && len(cfg.AIModels()) > 0 {
			if info, ok := extractAI(ctx, cfg, em, post, detail); ok {
				return info
			}
		}
		return translateInfo(ctx, em, post, detail)
	}
}

// extractAI 调用 AI 接口提取；成功返回 (info, true)，
// 未配置/全部模型失败/校验不合格返回纯文本降级与 false。
func extractAI(ctx context.Context, cfg *Config, em *ExitManager, post Post, detail *Detail) (*OfferInfo, bool) {
	content := truncateRunes(detail.Text, cfg.AIContentLimit)
	models := cfg.AIModels()
	if cfg.AIAPIKey == "" || len(models) == 0 {
		return fallbackInfo(post, detail), false
	}
	userPrompt := buildUserPrompt(post, content, detail)
	cands := em.ProxyCandidates("follow", "") // 固定跟随扫描出口
	timeout := time.Duration(cfg.AITimeout) * time.Second
	retries := cfg.AIMaxRetries
	if retries < 1 {
		retries = 1
	}
	for _, model := range models {
		for attempt := 0; attempt < retries; attempt++ {
			text, err := callChat(ctx, cfg, em, cands, timeout, model, userPrompt)
			if err != nil {
				continue
			}
			info, ok := ParseAIJSON(text)
			if !ok || !info.Validate() {
				continue // 解析失败或校验不合格：重试/换模型
			}
			info.Source = "ai"
			if detail.FromReply {
				sanitizeReplyInfo(info, detail)
			}
			normalizeAIPlans(info, post, detail)
			if IsNonOrderLink(info.OrderURL, "") {
				info.OrderURL = "" // BGP/LG 类不作购买链接，下方用排序结果补真链接
			}
			backfillIPFields(info, post, detail)
			if info.OrderURL == "" {
				info.OrderURL = guessOrderURL(detail)
			}
			return info, true
		}
	}
	return fallbackInfo(post, detail), false
}

// Validate 校验提取质量：非优惠判定（is_offer=false）本身即合格；
// 优惠帖要求商家/价格/套餐至少两项非空。
func (info *OfferInfo) Validate() bool {
	if info == nil {
		return false
	}
	if !info.IsOffer {
		return true
	}
	if len(info.Plans) >= 2 {
		return true
	}
	filled := 0
	for _, v := range []string{info.Merchant, info.Price, info.Plan} {
		if strings.TrimSpace(v) != "" {
			filled++
		}
	}
	return filled >= 2
}

var strongNonOfferPatterns = []string{
	"[request]", "[wtb]", "looking for", "want to buy", "seeking a", "seeking an",
	"any recommendations", "recommend me", "help me choose", "which provider",
}

// IsStrongNonOfferTitle 判断标题是否为明确求助帖（规则强判定，避免误杀只认这些）。
func IsStrongNonOfferTitle(title string) bool {
	lower := strings.ToLower(title)
	for _, pattern := range strongNonOfferPatterns {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
}

var priceSignalRe = regexp.MustCompile(`(?i)[$€£¥]\s?\d|\d+(\.\d+)?\s*(/|per\s+)(yr|year|mo|month|annum)|\d+%\s*off|coupon|promo code|order now|buy now|checkout|cart\.php|pid=`)

// LooksLikeOffer 规则预检：标题+正文含价格/周期/订购信号才像优惠帖；
// 明确求助标题直接判非优惠。仅作预检，引擎只对强判定跳过。
func LooksLikeOffer(title, text string) bool {
	if IsStrongNonOfferTitle(title) {
		return false
	}
	return priceSignalRe.MatchString(title + "\n" + text)
}

func buildUserPrompt(post Post, content string, detail *Detail) string {
	var b strings.Builder
	if detail.FromReply {
		// 回帖补推：正文是楼主新回复，标题只是背景。标题/首楼里的
		// 旧价格旧配置一律不用，提取不到新优惠就判非优惠。
		b.WriteString("这是楼主在旧帖里的新回复（活动更新），不是首帖。\n")
		b.WriteString("帖子标题（仅作商家背景，其中的旧价格/旧配置不要提取）：" + post.Title + "\n")
		if post.Author != "" {
			b.WriteString("发帖商家账号：" + post.Author + "\n")
		}
		b.WriteString("帖子链接：" + post.URL + "\n\n楼主回复正文（套餐配置/价格/优惠码/购买链接只能从这里提取，回复里没有的新优惠不要用标题或旧内容凑，is_offer 填 false）：\n" + content)
	} else {
		b.WriteString("帖子标题：" + post.Title + "\n")
		if post.Author != "" {
			b.WriteString("发帖商家账号：" + post.Author + "\n")
		}
		b.WriteString("帖子链接：" + post.URL + "\n\n正文：\n" + content)
	}
	if len(detail.OrderLinks) > 0 {
		b.WriteString("\n\n订购链接候选（按可能性排序）：")
		for _, link := range detail.OrderLinks {
			b.WriteString("\n- " + link.Text + " " + link.URL)
		}
	} else if len(detail.Links) > 0 {
		b.WriteString("\n\n正文中的链接：\n" + strings.Join(detail.Links, "\n"))
	}
	return b.String()
}

// callChat 调用 OpenAI 兼容的 /chat/completions，返回回复文本。
func callChat(ctx context.Context, cfg *Config, em *ExitManager, cands []Candidate,
	timeout time.Duration, model, userPrompt string) (string, error) {
	payload, _ := json.Marshal(map[string]any{
		"model":       model,
		"temperature": 0.2,
		"messages": []map[string]string{
			{"role": "system", "content": aiSystemPrompt},
			{"role": "user", "content": userPrompt},
		},
	})
	endpoint := strings.TrimRight(cfg.AIBaseURL, "/") + "/chat/completions"
	status, body, _, err := em.DoWithCandidates(cands, timeout, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+cfg.AIAPIKey)
		return req, nil
	})
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("AI 接口 HTTP %d: %s", status, truncateRunes(string(body), 200))
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || len(resp.Choices) == 0 {
		return "", fmt.Errorf("AI 响应解析失败")
	}
	return resp.Choices[0].Message.Content, nil
}

// ParseAIJSON 从 AI 回复中解析结构化 JSON（容忍代码围栏与前后杂字）。
// is_offer 字段缺失（旧模型输出）时默认 true，避免误判非优惠。
func ParseAIJSON(text string) (*OfferInfo, bool) {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	raw := []byte(text[start : end+1])
	var info OfferInfo
	if err := json.Unmarshal(raw, &info); err != nil {
		return nil, false
	}
	var probe struct {
		IsOffer *bool `json:"is_offer"`
	}
	_ = json.Unmarshal(raw, &probe)
	if probe.IsOffer == nil {
		info.IsOffer = true
	}
	if info.IsOffer && strings.TrimSpace(info.Merchant) == "" &&
		strings.TrimSpace(info.Plan) == "" && strings.TrimSpace(info.Price) == "" &&
		len(info.Plans) == 0 {
		return nil, false
	}
	return &info, true
}

// fallbackInfo 无 AI 时的纯文本提取：商家取发帖账号，价格取标题/正文首个价格，
// 摘要为正文纯文本截断，订购链接取排序首选。
func fallbackInfo(post Post, detail *Detail) *OfferInfo {
	summary := truncateRunes(strings.Join(strings.Fields(detail.Text), " "), 400)
	author := post.Author
	if author == "" && detail != nil {
		author = detail.Author
	}
	// 商家优先标题品牌名（发帖账号常与品牌不同，如账号 Skylight 发 PetroSky 帖）
	merchant := extractMerchant(post.Title, author)
	info := &OfferInfo{
		IsOffer:  !IsStrongNonOfferTitle(post.Title),
		Merchant: merchant,
		Summary:  summary,
		OrderURL: guessOrderURL(detail),
		Source:   "fallback",
	}
	// 关键词结构化提取：价格/套餐配置/优惠码，提取到才显示。
	// 回帖补推只从回复正文提取：标题常带首楼旧价格/旧配置且排在正文前，
	// 参与提取会先命中旧值，盖掉回复里的新值。
	extractTitle := post.Title
	if detail.FromReply {
		extractTitle = ""
		info.IsOffer = hasOfferKeywords(detail.Text)
	}
	extractKeywords(info, extractTitle, detail.Text)
	// 多套餐：按配置块逐块提取，顶层字段改为第一款（优惠码等不串款）
	if plans := extractPlanBlocks(extractTitle, detail.Text, detail.OrderLinks); len(plans) >= 2 {
		applyPlans(info, plans)
	}
	return info
}

var amountRe = regexp.MustCompile(`\d+(?:\.\d+)?`)

// backfillIPFields AI 漏抓 IP 时用关键词从正文补齐（回帖只认回复正文）；
// 多套餐全款都缺 IPv6 时视为共享配置补到每款，任一款有独立值不补避免串款。
func backfillIPFields(info *OfferInfo, post Post, detail *Detail) {
	title := post.Title
	if detail.FromReply {
		title = ""
	}
	full := title + "\n" + detail.Text
	normalizeIPFields(info)
	if info.IPv4 == "" {
		info.IPv4 = extractIPv4(full)
	}
	if info.IPv6 == "" {
		info.IPv6 = extractIPv6(full)
	} else if hasIPv6Negation(detail.Text) {
		info.IPv6 = ""
	}
	if len(info.Plans) >= 2 {
		allEmpty6 := true
		for _, p := range info.Plans {
			normalizeIPFields(p)
			if p.IPv6 != "" {
				allEmpty6 = false
			}
		}
		if allEmpty6 && info.IPv6 != "" {
			for _, p := range info.Plans {
				p.IPv6 = info.IPv6
			}
		}
		// 顶层同步第一款
		info.IPv4 = info.Plans[0].IPv4
		info.IPv6 = info.Plans[0].IPv6
	}
}

// sanitizeReplyInfo 回帖补推的 AI 结果校验：价格金额/优惠码/购买链接
// 必须能在回复正文（或回复链接）里找到，找不到视为拿了标题/首楼旧值，清除。
func sanitizeReplyInfo(info *OfferInfo, detail *Detail) {
	info.Promo = extractPromo(detail.Text) // 活动标记只认回复本身
	normalizeIPFields(info)
	if info.IPv6 != "" && extractIPv6(detail.Text) == "" {
		info.IPv6 = "" // 回复里没有 IPv6 证据，不拿首楼旧值
	}
	for _, p := range info.Plans {
		normalizeIPFields(p)
		if p.IPv6 != "" && extractIPv6(detail.Text) == "" {
			p.IPv6 = ""
		}
	}
	if info.Coupon != "" &&
		!strings.Contains(strings.ToLower(detail.Text), strings.ToLower(strings.TrimSpace(info.Coupon))) {
		info.Coupon = ""
	}
	if info.Price != "" {
		found := false
		for _, amount := range amountRe.FindAllString(info.Price, -1) {
			if strings.Contains(detail.Text, amount) {
				found = true
				break
			}
		}
		if !found {
			info.Price = ""
		}
	}
	if info.OrderURL != "" && IsNonOrderLink(info.OrderURL, "") {
		info.OrderURL = ""
	}
	if info.OrderURL != "" {
		found := false
		for _, link := range detail.OrderLinks {
			if link.URL == info.OrderURL {
				found = true
				break
			}
		}
		if !found {
			for _, u := range detail.Links {
				if u == info.OrderURL {
					found = true
					break
				}
			}
		}
		if !found {
			info.OrderURL = ""
		}
	}
}

// guessOrderURL 取订购入口首选：优先详情页排序好的 OrderLinks，
// 否则对旧式 Links 现场排序。
func guessOrderURL(detail *Detail) string {
	if detail == nil {
		return ""
	}
	if len(detail.OrderLinks) > 0 {
		return detail.OrderLinks[0].URL
	}
	var links []Link
	for _, u := range detail.Links {
		links = append(links, Link{URL: u})
	}
	if ranked := RankOrderLinks(links, detail.Author); len(ranked) > 0 {
		return ranked[0].URL
	}
	return ""
}

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit])
}
