package bot

// 关键词结构化提取：翻译/原文模式下用正则从标题+正文提取
// 价格/CPU/内存/硬盘/带宽流量/机房地点/优惠码/虚拟化，
// 拼成与 AI 线报接近的套餐配置行。提取到才显示。
// 作者：Alilang

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	priceWithPeriodRe = regexp.MustCompile(`(?i)(?:[$€£¥]|USD|EUR|GBP)\s?\d+(?:\.\d{1,2})?\s*(?:/|per\s+)\s*(?:mo|month|monthly|yr|year|yearly|annum|quarter|quarterly|qtr)\b|\d+(?:\.\d{1,2})?\s*€\s*(?:/|per\s+)?\s*(?:mo|month|monthly|yr|year|yearly|quarter|quarterly|qtr)\b`)
	pricePlainRe      = regexp.MustCompile(`(?i)(?:[$€£¥]|USD|EUR|GBP)\s?\d+(?:\.\d{1,2})?|\d+(?:\.\d{1,2})?\s*€`)
	discountRe        = regexp.MustCompile(`(?i)(\d{1,2})\s*%\s*(?:off|discount)`)
	recurringRe       = regexp.MustCompile(`(?i)\brecurring\b|renews? at (?:the )?same|renewal (?:price )?same|same price (?:on )?renew`)
	notRecurringRe    = regexp.MustCompile(`(?i)not recurring|first (?:payment|term|year) only|renewals? (?:are )?billed at (?:the )?regular`)

	cpuCoresRe     = regexp.MustCompile(`(?i)(\d+)\s*(?:x\s*)?(?:vcpu|vcore|cpu\s*cores?|cores?)\b`)
	cpuModelRe     = regexp.MustCompile(`(?i)(?:AMD\s+)?(?:EPYC\s*(?:\d{4}\w*|Milan|Genoa|Rome|Turin)|Ryzen\s*(?:[3579]\s*)?\d{4}X?(?:3D)?|Xeon\s*(?:Gold|Silver|Platinum|Bronze)?\s*[A-Z]?\d?-?\d{4}\w*|Core\s*i[3579][-\s]?\d{4}\w*)`)
	dedicatedCPURe = regexp.MustCompile(`(?i)dedicated\s+(?:cpu|v?cores?)|100%\s*cpu`)

	ramRe  = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(GB|MB)\s*(?:RAM|memory|DDR\d)\b`)
	ramRe2 = regexp.MustCompile(`(?i)(?:RAM|memory)\s*[:\-]?\s*(\d+(?:\.\d+)?)\s*(GB|MB)\b`)

	diskRe  = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(GB|TB)\s*(NVMe|SSD|HDD|storage|disk|space)\b`)
	diskRe2 = regexp.MustCompile(`(?i)(NVMe|SSD|HDD)\s*(?:storage|disk|space)?\s*[:\-]?\s*(\d+(?:\.\d+)?)\s*(GB|TB)\b`)

	bandwidthRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(Mbps|Gbps)\b`)
	trafficRe   = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(TB|GB)\s*(?:bandwidth|traffic|transfer|bw)\b`)
	unmeteredRe = regexp.MustCompile(`(?i)unmetered|unlimited\s+(?:bandwidth|traffic)`)

	locationLabelRe = regexp.MustCompile(`(?i)(?:location|datacenter|data\s*center|dc)\s*[:\-]\s*([A-Z][a-z]+(?:\s[A-Z][a-z]+)?)`)

	couponRe  = regexp.MustCompile(`(?i)(?:promo|coupon|discount|voucher)\s*code\s*[:\-]?\s*([A-Za-z0-9][A-Za-z0-9\-_]{2,29})`)
	couponRe2 = regexp.MustCompile(`(?i)(?:use\s+)?code\s*[:\-]\s*([A-Z0-9][A-Z0-9\-_]{2,29})|code\s+([A-Z][A-Z0-9\-_]{3,29})\b`)

	virtRe = regexp.MustCompile(`(?i)\b(KVM|OpenVZ|LXC|Xen|VMware|Hyper-V)\b`)

	ipv4OfferRe   = regexp.MustCompile(`(?i)(\d+)\s*x?\s*ipv4|ipv4\s*(?:&|and|\+)\s*ipv6|ipv4[^\n]{0,20}(?:included|address)`)
	ipv6OfferRe   = regexp.MustCompile(`(?i)ipv6|/(?:64|48|56)\b`)
	ddosRe        = regexp.MustCompile(`(?i)ddos\s*(?:protection|mitigation|protected)?`)
	snapshotRe    = regexp.MustCompile(`(?i)(\d+)\s*(?:free\s+)?snapshots?|snapshots?\s*(?:included|free)`)
	backupRe      = regexp.MustCompile(`(?i)(?:free\s+)?(?:offsite\s+)?backups?\s*(?:included|free)|free[^\n]{0,20}backups?`)
	setupFeeRe    = regexp.MustCompile(`(?i)no setup fee|free setup|setup fee\s*[:\-]?\s*(?:[$€£]\s?\d+(?:\.\d{1,2})?|free)`)
	refundRe      = regexp.MustCompile(`(?i)(\d+)[- ]day\s+(?:money[- ]back|refund)|money[- ]back guarantee`)
	paymentRe     = regexp.MustCompile(`(?i)\b(paypal|crypto|bitcoin|alipay|credit card)\b`)
	panelRe       = regexp.MustCompile(`(?i)\b(virtualizor|solusvm|proxmox|cpanel|directadmin|plesk)\b`)
	natRe         = regexp.MustCompile(`(?i)\bNAT\b`)
	bgpRe         = regexp.MustCompile(`(?i)(?:free\s+)?\bBGP\b`)
	slashConfigRe = regexp.MustCompile(`(?i)(\d+)\s*vcpu\s*/\s*(\d+(?:\.\d+)?)\s*GB\s*/\s*(\d+(?:\.\d+)?)\s*GB`)
)

// knownLocations 是常见机房城市，正文出现即认作地点。
var knownLocations = []string{
	"Frankfurt", "Amsterdam", "London", "Paris", "Tokyo", "Singapore",
	"Hong Kong", "Los Angeles", "New York", "Chicago", "Dallas", "Seattle",
	"Phoenix", "Toronto", "Sydney", "Seoul", "Taipei", "Warsaw", "Stockholm",
	"Zurich", "Milan", "Madrid", "Ashburn", "Miami", "Atlanta", "Denver",
	"San Jose", "Las Vegas", "Bucharest", "Sofia", "Prague", "Vienna",
	"Berlin", "Munich", "Helsinki", "Oslo", "Copenhagen", "Dublin",
	"Brussels", "Luxembourg", "Nuremberg", "Falkenstein", "Hillsboro",
	"Buffalo", "Kansas City", "Mumbai", "Jakarta", "Bangkok", "Manila",
	"Johannesburg", "Sao Paulo", "Mexico City", "Istanbul", "Bursa",
	"Silicon Valley", "Oregon", "Virginia", "Netherlands", "Germany",
	"Korea", "Seoul", "Japan", "Osaka", "India", "Delhi", "Chennai",
	"Canada", "Montreal", "Vancouver", "Australia", "Perth", "Melbourne",
	"Poland", "Czech", "Romania", "Bulgaria", "Turkey", "Uruguay",
	"New Jersey", "Utah", "Texas", "California", "Florida", "Georgia",
	"Kansas", "Missouri", "Illinois", "Ohio", "Michigan", "Minnesota",
}

// extractKeywords 从标题+正文提取结构化字段，填入 info 的
// Plan（配置行）/ Price / Coupon。已有值不覆盖。
func extractKeywords(info *OfferInfo, title, text string) {
	full := title + "\n" + text
	if info.Price == "" {
		info.Price = extractPrice(full)
	}
	if info.Coupon == "" {
		info.Coupon = extractCoupon(full)
	}
	if info.Plan == "" {
		info.Plan = extractPlan(title, text)
	}
}

func extractPrice(text string) string {
	price := strings.TrimSpace(priceWithPeriodRe.FindString(text))
	if price == "" {
		price = strings.TrimSpace(pricePlainRe.FindString(text))
	}
	if price == "" {
		return ""
	}
	var notes []string
	if m := discountRe.FindStringSubmatch(text); m != nil {
		notes = append(notes, m[1]+"% OFF")
	}
	if notRecurringRe.MatchString(text) {
		notes = append(notes, "首期优惠，续费原价")
	} else if recurringRe.MatchString(text) {
		notes = append(notes, "续费同价")
	}
	if len(notes) > 0 {
		price += "（" + strings.Join(notes, "，") + "）"
	}
	return price
}

func extractCoupon(text string) string {
	if m := couponRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	if m := couponRe2.FindStringSubmatch(text); m != nil {
		if m[1] != "" {
			return m[1]
		}
		return m[2]
	}
	return ""
}

// extractPlan 拼套餐配置行：CPU / 内存 / 硬盘 / 带宽·流量 / 地点 / 虚拟化。
// 字段从标题+正文提取；CPU 型号正文优先（标题常堆多个型号营销词）。
func extractPlan(title, text string) string {
	full := title + "\n" + text
	_ = full
	var parts []string
	if cpu := extractCPUFrom(title, text); cpu != "" {
		parts = append(parts, cpu)
	}
	if ram := extractRAM(full); ram != "" {
		parts = append(parts, ram)
	}
	if disk := extractDisk(full); disk != "" {
		parts = append(parts, disk)
	}
	if bw := extractBandwidth(full); bw != "" {
		parts = append(parts, bw)
	}
	if loc := extractLocation(full); loc != "" {
		parts = append(parts, loc)
	}
	if m := virtRe.FindString(full); m != "" {
		parts = append(parts, strings.ToUpper(m[:1])+m[1:])
	}
	if extras := extractExtras(full); len(extras) > 0 {
		parts = append(parts, strings.Join(extras, " · "))
	}
	return strings.Join(parts, " / ")
}

func extractCPUFrom(title, text string) string {
	// 型号正文优先，核数标题+正文
	if cpu := extractCPU(text); cpu != "" && cpuModelRe.MatchString(text) {
		return cpu
	}
	return extractCPU(title + "\n" + text)
}

func extractCPU(text string) string {
	cores := ""
	for _, m := range cpuCoresRe.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 128 {
			cores = m[1] + " vCore"
			break
		}
	}
	model := strings.Join(strings.Fields(cpuModelRe.FindString(text)), " ")
	if dedicatedCPURe.MatchString(text) && cores != "" {
		cores = "独享" + cores
	}
	switch {
	case cores != "" && model != "":
		return cores + " " + model
	case cores != "":
		return cores
	default:
		return model
	}
}

func extractRAM(text string) string {
	if m := slashConfigRe.FindStringSubmatch(text); m != nil {
		return m[2] + "GB RAM"
	}
	if m := ramRe.FindStringSubmatch(text); m != nil {
		return m[1] + strings.ToUpper(m[2]) + " RAM"
	}
	if m := ramRe2.FindStringSubmatch(text); m != nil {
		return m[1] + strings.ToUpper(m[2]) + " RAM"
	}
	return ""
}

func extractDisk(text string) string {
	if m := slashConfigRe.FindStringSubmatch(text); m != nil {
		return m[3] + "GB 硬盘"
	}
	if m := diskRe.FindStringSubmatch(text); m != nil {
		return m[1] + strings.ToUpper(m[2]) + " " + normalizeDiskType(m[3])
	}
	if m := diskRe2.FindStringSubmatch(text); m != nil {
		return m[2] + strings.ToUpper(m[3]) + " " + normalizeDiskType(m[1])
	}
	return ""
}

func normalizeDiskType(s string) string {
	switch strings.ToLower(s) {
	case "nvme":
		return "NVMe"
	case "ssd":
		return "SSD"
	case "hdd":
		return "HDD"
	default:
		return "硬盘"
	}
}

func extractBandwidth(text string) string {
	var parts []string
	if m := bandwidthRe.FindStringSubmatch(text); m != nil {
		unit := "Mbps"
		if strings.EqualFold(m[2], "gbps") {
			unit = "Gbps"
		}
		parts = append(parts, m[1]+" "+unit)
	}
	if unmeteredRe.MatchString(text) {
		parts = append(parts, "不限流量")
	} else if m := trafficRe.FindStringSubmatch(text); m != nil {
		parts = append(parts, m[1]+" "+strings.ToUpper(m[2])+" 流量")
	}
	return strings.Join(parts, " · ")
}

func extractLocation(text string) string {
	if m := locationLabelRe.FindStringSubmatch(text); m != nil {
		loc := strings.TrimSpace(m[1])
		// 避免把 "Location: Our" 之类误认，只接受已知城市或两词地名
		for _, known := range knownLocations {
			if strings.EqualFold(loc, known) || strings.HasPrefix(strings.ToLower(loc), strings.ToLower(known)) {
				return known
			}
		}
		if strings.Contains(loc, " ") {
			return loc
		}
	}
	for _, known := range knownLocations {
		if regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(known) + `\b`).MatchString(text) {
			return known
		}
	}
	return ""
}

// extractExtras 提取高频附加字段（79 帖样本统计：IPv4 81%、DDoS 44%、
// 快照/备份 44%、付款 54%、面板 31%、退款 29%），提取到才显示。
func extractExtras(text string) []string {
	var extras []string
	if m := ipv4OfferRe.FindStringSubmatch(text); m != nil {
		if m[1] != "" && m[1] != "1" {
			extras = append(extras, m[1]+"×IPv4")
		} else {
			extras = append(extras, "IPv4")
		}
		if ipv6OfferRe.MatchString(text) {
			extras[len(extras)-1] += "+IPv6"
		}
	} else if ipv6OfferRe.MatchString(text) {
		extras = append(extras, "IPv6")
	}
	if ddosRe.MatchString(text) {
		extras = append(extras, "DDoS防护")
	}
	if m := snapshotRe.FindStringSubmatch(text); m != nil {
		if m[1] != "" {
			extras = append(extras, m[1]+"个快照")
		} else {
			extras = append(extras, "快照")
		}
	} else if backupRe.MatchString(text) {
		extras = append(extras, "备份")
	}
	if setupFeeRe.MatchString(text) {
		extras = append(extras, "免安装费")
	}
	if m := refundRe.FindStringSubmatch(text); m != nil {
		if m[1] != "" {
			extras = append(extras, m[1]+"天退款")
		} else {
			extras = append(extras, "退款保证")
		}
	}
	if m := panelRe.FindString(text); m != "" {
		extras = append(extras, m+"面板")
	}
	if natRe.MatchString(text) {
		extras = append(extras, "NAT")
	}
	if bgpRe.MatchString(text) {
		extras = append(extras, "BGP")
	}
	seen := map[string]bool{}
	var pays []string
	for _, m := range paymentRe.FindAllStringSubmatch(text, -1) {
		name := strings.ToLower(m[1])
		if !seen[name] {
			seen[name] = true
			pays = append(pays, name)
		}
	}
	if len(pays) > 0 {
		extras = append(extras, "付款:"+strings.Join(pays, "/"))
	}
	return extras
}

// hasOfferKeywords 判断文本是否含配置/价格/优惠码关键词（回帖补推判定）：
// 价格或优惠码命中，或配置字段（CPU/内存/硬盘/带宽）命中至少两类。
func hasOfferKeywords(text string) bool {
	if pricePlainRe.MatchString(text) || extractCoupon(text) != "" {
		return true
	}
	hits := 0
	for _, re := range []*regexp.Regexp{cpuCoresRe, ramRe, diskRe, bandwidthRe, trafficRe} {
		if re.MatchString(text) {
			hits++
		}
	}
	return hits >= 2
}
