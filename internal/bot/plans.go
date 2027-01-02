package bot

// 多套餐提取：一个帖子/楼主回复里有多个配置时，按配置块切分逐块提取，
// 每个套餐独立的配置/价格/优惠码/购买链接，不把多款字段混成一款。
// 切分锚点依次尝试：表格行（一行一款）-> 订购链接（链接就近归属其
// 上方配置组，链接后的价格/优惠码行归该款）-> 带周期价格。
// 切不出至少两款有效配置时返回 nil，调用方走原单套餐逻辑，行为不变。

import (
	"strconv"
	"strings"
)

// planBlock 是一段配置块文本及其订购链接。
type planBlock struct {
	text string
	link string
	name string
}

// specCategories 返回一行命中的配置类别数（CPU/内存/硬盘/网络）。
func specCategories(line string) int {
	n := 0
	if slashConfigRe.MatchString(line) {
		return 3
	}
	if cpuCoresRe.MatchString(line) {
		n++
	}
	if ramRe.MatchString(line) || ramRe2.MatchString(line) {
		n++
	}
	if diskRe.MatchString(line) || diskRe2.MatchString(line) {
		n++
	}
	if bandwidthRe.MatchString(line) || trafficRe.MatchString(line) {
		n++
	}
	return n
}

// isSpecLine 判断一行是否为配置行（含 IPv4/虚拟化等附属配置行）。
func isSpecLine(line string) bool {
	if specCategories(line) > 0 {
		return true
	}
	lower := strings.ToLower(line)
	return strings.Contains(lower, "ipv4") || strings.Contains(lower, "ipv6") ||
		virtRe.MatchString(line)
}

func isPriceLine(line string) bool {
	return priceWithPeriodRe.MatchString(line)
}

func isCouponLine(line string) bool {
	return extractCoupon(line) != ""
}

func isLinkLine(line string) bool {
	return strings.Contains(line, "http://") || strings.Contains(line, "https://")
}

// isPlanNameLine 判断一行是否像套餐名：短、无带周期价格/优惠码/链接、
// 不是完整句子。套餐名可含型号与无周期金额（如 "EPYC $1 Server"）。
func isPlanNameLine(line string) bool {
	if line == "" || len([]rune(line)) > 80 {
		return false
	}
	// 含 KVM 等虚拟化词的短行仍可能是套餐名（Intel KVM 4GB），
	// 只要没有 CPU/内存/硬盘/网络配置字段
	if specCategories(line) > 0 || isPriceLine(line) || isCouponLine(line) || isLinkLine(line) {
		return false
	}
	lower := strings.ToLower(line)
	if strings.Contains(lower, "ipv4") || strings.Contains(lower, "ipv6") {
		return false
	}
	if strings.HasSuffix(line, ".") || strings.HasSuffix(line, "。") ||
		strings.HasSuffix(line, "!") || strings.HasSuffix(line, "?") {
		return false
	}
	return true
}

// nonEmptyLines 把正文拆成去空行后的行列表。
func nonEmptyLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// blockStart 从锚点行向上找配置组起点：连续配置/价格/优惠码行，
// 再向上包含一行套餐名即止；长散文行与上一款的锚点行不越过。
// minStart 是允许的最早行号（上一款结束的下一行）。
func blockStart(lines []string, anchor, minStart int) int {
	start := anchor
	for i := anchor - 1; i >= minStart && anchor-i <= 16; i-- {
		line := lines[i]
		switch {
		case isLinkLine(line):
			return start // 上一款的链接行，不越过
		case isPlanNameLine(line) && specCategories(line) == 0 && virtRe.MatchString(line):
			return i // 含虚拟化词的套餐名（Intel KVM 4GB）是块首
		case isSpecLine(line) || isPriceLine(line) || isCouponLine(line):
			start = i
		case isPlanNameLine(line):
			return i // 套餐名是块首
		default:
			return start
		}
	}
	return start
}

// blockEnd 从锚点行向下包含紧随的价格/优惠码行（价格常写在链接后），
// 遇到配置行/套餐名/链接行即止，最多向下看 3 行。
func blockEnd(lines []string, anchor int) int {
	end := anchor
	for i := anchor + 1; i < len(lines) && i <= anchor+3; i++ {
		line := lines[i]
		if isSpecLine(line) || isLinkLine(line) || isPlanNameLine(line) {
			break
		}
		if isPriceLine(line) || isCouponLine(line) || discountRe.MatchString(line) {
			end = i
			continue
		}
		break
	}
	return end
}

// validPlanBlock 校验配置块：至少两类配置字段，且有价格/优惠码/链接之一。
func validPlanBlock(b planBlock) bool {
	cats := 0
	for _, line := range nonEmptyLines(b.text) {
		cats += specCategories(line)
	}
	if cats < 2 {
		return false
	}
	return b.link != "" || isPriceLine(b.text) || extractCoupon(b.text) != ""
}

// dedupePlanBlocks 按配置块文本去重（同一款重复罗列只留一份）。
func dedupePlanBlocks(blocks []planBlock) []planBlock {
	seen := map[string]bool{}
	var out []planBlock
	for _, b := range blocks {
		key := strings.Join(strings.Fields(strings.ToLower(b.text)), " ")
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, b)
	}
	return out
}

var strongOrderWords = []string{
	"cart", "order", "buy", "billing", "checkout", "pid=", "add&pid",
	"aff.php", "aff=", "store", "product", "package", "plan", "vps",
	"server", "hosting", "subscribe",
}

// isStrongOrderLink 判断链接是否像订购链接（排除 Looking Glass/状态页等
// 商家站内普通链接，它们不能当套餐锚点）。
func isStrongOrderLink(link Link) bool {
	if IsNonOrderLink(link.URL, link.Text) {
		return false // BGP/LG/测速/状态类不作配置块锚点
	}
	haystack := strings.ToLower(link.URL + " " + link.Text)
	for _, kw := range strongOrderWords {
		if strings.Contains(haystack, kw) {
			return true
		}
	}
	return false
}

// splitPlanBlocks 把正文切成多个配置块；切不出至少两款返回 nil。
func splitPlanBlocks(text string, orderLinks []Link) []planBlock {
	lines := nonEmptyLines(text)
	if len(lines) < 4 {
		return nil
	}
	// 策略一：表格行，一行一款（行内含至少两类配置 + 价格/链接）。
	var rowBlocks []planBlock
	for _, line := range lines {
		if specCategories(line) >= 2 && (isPriceLine(line) || isLinkLine(line)) {
			b := planBlock{text: line}
			if idx := strings.Index(line, "http"); idx >= 0 {
				b.link = strings.TrimRight(strings.Fields(line[idx:])[0], ")）]>,")
				if IsNonOrderLink(b.link, line) {
					b.link = "" // 表格行里的 BGP/LG 链接不作购买链接
				}
			}
			rowBlocks = append(rowBlocks, b)
		}
	}
	if rowBlocks = dedupePlanBlocks(rowBlocks); len(rowBlocks) >= 2 {
		return rowBlocks
	}
	// 策略二：订购链接锚点。链接须出现在正文里，按出现顺序切分，
	// 每款的链接就近归属（按钮链接渲染为 "文字 (URL)" 同样在正文里）。
	type anchor struct {
		line int
		url  string
	}
	var anchors []anchor
	seenURL := map[string]bool{}
	for _, link := range orderLinks {
		if link.URL == "" || seenURL[link.URL] || !isStrongOrderLink(link) {
			continue
		}
		for i, line := range lines {
			if strings.Contains(line, link.URL) {
				anchors = append(anchors, anchor{i, link.URL})
				seenURL[link.URL] = true
				break
			}
		}
	}
	// 按行号排序（OrderLinks 是按可能性排序，不是出现顺序）
	for i := 1; i < len(anchors); i++ {
		for j := i; j > 0 && anchors[j].line < anchors[j-1].line; j-- {
			anchors[j], anchors[j-1] = anchors[j-1], anchors[j]
		}
	}
	if len(anchors) >= 2 {
		var blocks []planBlock
		minStart := 0
		for _, a := range anchors {
			start := blockStart(lines, a.line, minStart)
			end := blockEnd(lines, a.line)
			b := planBlock{text: strings.Join(lines[start:end+1], "\n"), link: a.url}
			if validPlanBlock(b) {
				blocks = append(blocks, b)
				minStart = end + 1
			}
		}
		if blocks = dedupePlanBlocks(blocks); len(blocks) >= 2 {
			return blocks
		}
	}
	// 策略三：带周期价格锚点（多款共用一个订购链接时）。
	var blocks []planBlock
	minStart := 0
	for i, line := range lines {
		if i < minStart || !isPriceLine(line) || isLinkLine(line) {
			continue
		}
		start := blockStart(lines, i, minStart)
		end := blockEnd(lines, i)
		b := planBlock{text: strings.Join(lines[start:end+1], "\n")}
		if validPlanBlock(b) {
			blocks = append(blocks, b)
			minStart = end + 1
		}
	}
	if blocks = dedupePlanBlocks(blocks); len(blocks) >= 2 {
		// 共用链接：全部款共用首选订购链接
		if len(orderLinks) > 0 {
			for i := range blocks {
				if blocks[i].link == "" {
					blocks[i].link = orderLinks[0].URL
				}
			}
		}
		return blocks
	}
	return nil
}

// extractPlanBlocks 逐块关键词提取，返回多套餐列表（至少两款才返回）。
// 共享字段（地点/虚拟化/附加/活动）从全文补齐，配置/价格/优惠码/链接
// 严格只认本块，不串款。title 仅用于共享地点/活动，回复补推时传空。
func extractPlanBlocks(title, text string, orderLinks []Link) []*OfferInfo {
	blocks := splitPlanBlocks(text, orderLinks)
	if len(blocks) < 2 {
		return nil
	}
	shared := &OfferInfo{}
	extractKeywords(shared, title, text)
	// 块外共享地点：地点清单常写在配置块之外（如 Locations: A, B, C），
	// 全部套餐可用；块内地点是该款专属。两者合并，不把别款专属地点串过来。
	outside := text
	for _, b := range blocks {
		outside = strings.Replace(outside, b.text, " ", 1)
	}
	sharedLoc := chineseLocation(extractLocation(title + "\n" + outside))
	var plans []*OfferInfo
	for _, b := range blocks {
		plan := &OfferInfo{OrderURL: b.link, BlockText: b.text}
		extractKeywords(plan, "", b.text)
		// 套餐名：块首行像套餐名则取之
		if lines := nonEmptyLines(b.text); len(lines) > 0 && isPlanNameLine(lines[0]) {
			plan.Name = lines[0]
		}
		plan.Location = mergeLocations(plan.Location, sharedLoc)
		if plan.Location == "" {
			plan.Location = shared.Location
		}
		if plan.Virt == "" {
			plan.Virt = shared.Virt
		}
		if plan.Extras == "" {
			plan.Extras = shared.Extras
		}
		if plan.Promo == "" {
			plan.Promo = shared.Promo
		}
		plans = append(plans, plan)
	}
	// 全款都缺的字段视为共享配置（如两款同 CPU、共用一个优惠码），
	// 从全文补齐；任一款有独立值时不补，避免串款。
	allEmpty := func(get func(*OfferInfo) string) bool {
		for _, plan := range plans {
			if get(plan) != "" {
				return false
			}
		}
		return true
	}
	if allEmpty(func(p *OfferInfo) string { return p.CPU }) {
		for _, plan := range plans {
			plan.CPU = shared.CPU
		}
	}
	if allEmpty(func(p *OfferInfo) string { return p.IPv4 }) {
		for _, plan := range plans {
			plan.IPv4 = shared.IPv4
		}
	}
	if allEmpty(func(p *OfferInfo) string { return p.IPv6 }) {
		for _, plan := range plans {
			plan.IPv6 = shared.IPv6
		}
	}
	// 共享 CPU 型号（如全文统一 Xeon Gold 6140）补到没型号的款
	if model := cpuModelRe.FindString(shared.CPU); model != "" {
		for _, plan := range plans {
			if plan.CPU != "" && !cpuModelRe.MatchString(plan.CPU) {
				plan.CPU += " " + strings.Join(strings.Fields(model), " ")
			}
		}
	}
	if allEmpty(func(p *OfferInfo) string { return p.Coupon }) {
		for _, plan := range plans {
			plan.Coupon = shared.Coupon
		}
	}
	return plans
}

// applyPlans 把多套餐挂到 info 上，顶层字段同步为第一款（兼容单套餐
// 消费方：摘要、去重、旧 payload）。
func applyPlans(info *OfferInfo, plans []*OfferInfo) {
	if len(plans) < 2 {
		return
	}
	info.Plans = plans
	first := plans[0]
	info.Name = first.Name
	info.Plan = first.Plan
	info.CPU = first.CPU
	info.RAM = first.RAM
	info.Disk = first.Disk
	info.Network = first.Network
	info.Virt = first.Virt
	info.IPv4 = first.IPv4
	info.IPv6 = first.IPv6
	info.Location = first.Location
	info.Extras = first.Extras
	info.Price = first.Price
	info.Coupon = first.Coupon
	if first.Promo != "" {
		info.Promo = first.Promo
	}
	if first.OrderURL != "" {
		info.OrderURL = first.OrderURL
	}
}

// numberInText 判断数字是否作为独立数值出现在文本里（容忍 12 与
// 12.00、5.5 与 5.50 等写法差异；不认 112 里的 12、12.99 里的 99）。
func numberInText(text, num string) bool {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return strings.Contains(text, num)
	}
	variants := map[string]bool{num: true}
	variants[strconv.FormatFloat(f, 'f', -1, 64)] = true
	variants[strconv.FormatFloat(f, 'f', 2, 64)] = true
	variants[strconv.FormatFloat(f, 'f', 1, 64)] = true
	if f == float64(int64(f)) {
		variants[strconv.FormatInt(int64(f), 10)] = true
	}
	for v := range variants {
		for start := 0; ; {
			i := strings.Index(text[start:], v)
			if i < 0 {
				break
			}
			i += start
			beforeOK := i == 0 || !(text[i-1] >= '0' && text[i-1] <= '9' || text[i-1] == '.')
			end := i + len(v)
			afterOK := end >= len(text) || !(text[end] >= '0' && text[end] <= '9')
			if beforeOK && afterOK {
				return true
			}
			start = i + 1
		}
	}
	return false
}

// priceInText 价格里至少一个金额能在来源文本找到独立数值。
func priceInText(text, price string) bool {
	for _, amount := range amountRe.FindAllString(price, -1) {
		if numberInText(text, amount) {
			return true
		}
	}
	return false
}

// specFieldInText 配置字段（CPU/内存/硬盘）的首个数字能在来源文本找到；
// 无数字的字段（如纯型号）不校验。4096MB→4GB 这类换算数字对不上时
// 清字段不丢款，价格证据才是套餐真伪的硬门槛。
func specFieldInText(text, field string) bool {
	num := amountRe.FindString(field)
	if num == "" {
		return true
	}
	return numberInText(text, num)
}

// sanitizePlan 校验一款套餐的优惠码/价格金额/购买链接必须能在正文或
// 链接列表里找到，找不到视为编造或串了别款/旧内容，清除。
func sanitizePlan(plan *OfferInfo, detail *Detail) {
	normalizeIPFields(plan)
	if plan.IPv6 != "" && extractIPv6(detail.Text) == "" {
		plan.IPv6 = ""
	}
	if plan.Coupon != "" &&
		!strings.Contains(strings.ToLower(detail.Text), strings.ToLower(strings.TrimSpace(plan.Coupon))) {
		plan.Coupon = ""
	}
	if plan.Price != "" && !priceInText(detail.Text, plan.Price) {
		plan.Price = ""
	}
	// 配置数字在来源文本找不到的字段清除（AI 编的配置不推）
	if plan.CPU != "" && !specFieldInText(detail.Text, plan.CPU) {
		plan.CPU = ""
	}
	if plan.RAM != "" && !specFieldInText(detail.Text, plan.RAM) {
		plan.RAM = ""
	}
	if plan.Disk != "" && !specFieldInText(detail.Text, plan.Disk) {
		plan.Disk = ""
	}
	if plan.OrderURL != "" && IsNonOrderLink(plan.OrderURL, "") {
		plan.OrderURL = "" // AI 把 BGP/LG 类链接当购买链接，清除
	}
	if plan.OrderURL != "" {
		found := false
		for _, link := range detail.OrderLinks {
			if link.URL == plan.OrderURL {
				found = true
				break
			}
		}
		if !found {
			for _, u := range detail.Links {
				if u == plan.OrderURL {
					found = true
					break
				}
			}
		}
		if !found {
			plan.OrderURL = ""
		}
	}
}

// normalizeAIPlans 整理 AI 返回的多套餐：逐款校验；只有一款时并入顶层
// 走单套餐；AI 没拆出多款但关键词切分能拆时，用关键词多套餐补齐
// （商家/活动仍用 AI 的），保证多配置不丢。
func normalizeAIPlans(info *OfferInfo, post Post, detail *Detail) {
	var plans []*OfferInfo
	for _, p := range info.Plans {
		if p == nil {
			continue
		}
		hadPrice := strings.TrimSpace(p.Price) != ""
		sanitizePlan(p, detail)
		if hadPrice && p.Price == "" && p.Coupon == "" {
			continue // 价格在来源文本找不到：编造/串款套餐整款丢弃，不推
		}
		if p.Price == "" && p.Coupon == "" && p.CPU == "" && p.RAM == "" &&
			p.Disk == "" && p.Plan == "" {
			continue // 空款丢弃
		}
		plans = append(plans, p)
	}
	if len(plans) >= 2 {
		applyPlans(info, plans)
		return
	}
	info.Plans = nil
	if len(plans) == 1 {
		// 单款并入顶层缺失字段
		one := plans[0]
		if info.Name == "" {
			info.Name = one.Name
		}
		if info.CPU == "" {
			info.CPU = one.CPU
		}
		if info.RAM == "" {
			info.RAM = one.RAM
		}
		if info.Disk == "" {
			info.Disk = one.Disk
		}
		if info.Network == "" {
			info.Network = one.Network
		}
		if info.IPv4 == "" {
			info.IPv4 = one.IPv4
		}
		if info.IPv6 == "" {
			info.IPv6 = one.IPv6
		}
		if info.Price == "" {
			info.Price = one.Price
		}
		if info.Coupon == "" {
			info.Coupon = one.Coupon
		}
		if info.OrderURL == "" {
			info.OrderURL = one.OrderURL
		}
	}
	title := post.Title
	if detail.FromReply {
		title = ""
	}
	if kwPlans := extractPlanBlocks(title, detail.Text, detail.OrderLinks); len(kwPlans) >= 2 {
		applyPlans(info, kwPlans)
	}
}

// mergeLocations 合并两组 " / " 分隔地点并去重，保持顺序。
func mergeLocations(a, b string) string {
	seen := map[string]bool{}
	var out []string
	for _, s := range []string{a, b} {
		for _, part := range strings.Split(s, " / ") {
			part = strings.TrimSpace(part)
			if part != "" && !seen[part] {
				seen[part] = true
				out = append(out, part)
			}
		}
	}
	return strings.Join(out, " / ")
}
