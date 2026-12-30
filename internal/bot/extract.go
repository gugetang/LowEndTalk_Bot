package bot

// 关键词结构化提取：翻译/原文模式下用正则从标题+正文提取
// 价格/CPU/内存/硬盘/带宽流量/机房地点/优惠码/虚拟化，
// 拼成与 AI 线报接近的套餐配置行。提取到才显示。
// 作者：Alilang

import (
	"regexp"
	"strings"
)

var (
	priceWithPeriodRe = regexp.MustCompile(`(?i)(?:[$€£¥]|USD|EUR|GBP)\s?\d+(?:\.\d{1,2})?\s*(?:/|per\s+)\s*(?:mo|month|yr|year|annum|quarter|qtr)\b`)
	pricePlainRe      = regexp.MustCompile(`(?i)(?:[$€£¥]|USD|EUR|GBP)\s?\d+(?:\.\d{1,2})?`)

	cpuCoresRe = regexp.MustCompile(`(?i)(\d+)\s*(?:x\s*)?(?:vcpu|vcore|cpu\s*cores?|cores?)\b`)
	cpuModelRe = regexp.MustCompile(`(?i)(?:AMD\s+)?(?:EPYC\s*\d{4}\w*|Ryzen\s*[3579]\s*\d{4}X?|Xeon\s*[A-Z]?\d?-?\d{4}\w*|Core\s*i[3579][-\s]?\d{4}\w*)`)

	ramRe  = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(GB|MB)\s*(?:RAM|memory|DDR\d)\b`)
	ramRe2 = regexp.MustCompile(`(?i)(?:RAM|memory)\s*[:\-]?\s*(\d+(?:\.\d+)?)\s*(GB|MB)\b`)

	diskRe  = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(GB|TB)\s*(NVMe|SSD|HDD|storage|disk|space)\b`)
	diskRe2 = regexp.MustCompile(`(?i)(NVMe|SSD|HDD)\s*(?:storage|disk|space)?\s*[:\-]?\s*(\d+(?:\.\d+)?)\s*(GB|TB)\b`)

	bandwidthRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(Mbps|Gbps)\b`)
	trafficRe   = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(TB|GB)\s*(?:bandwidth|traffic|transfer)\b`)
	unmeteredRe = regexp.MustCompile(`(?i)unmetered|unlimited\s+(?:bandwidth|traffic)`)

	locationLabelRe = regexp.MustCompile(`(?i)(?:location|datacenter|data\s*center|dc)\s*[:\-]\s*([A-Z][a-z]+(?:\s[A-Z][a-z]+)?)`)

	couponRe  = regexp.MustCompile(`(?i)(?:promo|coupon|discount|voucher)\s*code\s*[:\-]?\s*([A-Za-z0-9][A-Za-z0-9\-_]{2,29})`)
	couponRe2 = regexp.MustCompile(`(?i)use\s+code\s+([A-Z0-9][A-Z0-9\-_]{3,29})`)

	virtRe = regexp.MustCompile(`(?i)\b(KVM|OpenVZ|LXC|Xen|VMware|Hyper-V)\b`)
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
		info.Plan = extractPlan(full)
	}
}

func extractPrice(text string) string {
	if m := priceWithPeriodRe.FindString(text); m != "" {
		return strings.TrimSpace(m)
	}
	return strings.TrimSpace(pricePlainRe.FindString(text))
}

func extractCoupon(text string) string {
	if m := couponRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	if m := couponRe2.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// extractPlan 拼套餐配置行：CPU / 内存 / 硬盘 / 带宽·流量 / 地点 / 虚拟化。
func extractPlan(text string) string {
	var parts []string
	if cpu := extractCPU(text); cpu != "" {
		parts = append(parts, cpu)
	}
	if ram := extractRAM(text); ram != "" {
		parts = append(parts, ram)
	}
	if disk := extractDisk(text); disk != "" {
		parts = append(parts, disk)
	}
	if bw := extractBandwidth(text); bw != "" {
		parts = append(parts, bw)
	}
	if loc := extractLocation(text); loc != "" {
		parts = append(parts, loc)
	}
	if m := virtRe.FindString(text); m != "" {
		parts = append(parts, strings.ToUpper(m[:1])+m[1:])
	}
	return strings.Join(parts, " / ")
}

func extractCPU(text string) string {
	cores := ""
	if m := cpuCoresRe.FindStringSubmatch(text); m != nil {
		cores = m[1] + " vCore"
	}
	model := strings.Join(strings.Fields(cpuModelRe.FindString(text)), " ")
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
	if m := ramRe.FindStringSubmatch(text); m != nil {
		return m[1] + strings.ToUpper(m[2]) + " RAM"
	}
	if m := ramRe2.FindStringSubmatch(text); m != nil {
		return m[1] + strings.ToUpper(m[2]) + " RAM"
	}
	return ""
}

func extractDisk(text string) string {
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
