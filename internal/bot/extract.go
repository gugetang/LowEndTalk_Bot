package bot

// 关键词结构化提取：翻译/原文模式下用正则从标题+正文提取
// 价格/CPU/内存/硬盘/带宽流量/机房地点/优惠码/虚拟化，
// 拼成与 AI 线报接近的套餐配置行。提取到才显示。
//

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

	cpuCoresRe     = regexp.MustCompile(`(?i)(\d+)\s*(?:x\s*)?(?:vcpus?|vcores?|cpu\s*cores?|cores?)\b`)
	cpuModelRe     = regexp.MustCompile(`(?i)(?:AMD\s+)?(?:EPYC(?:\s*(?:\d{4}\w*|Milan|Genoa|Rome|Turin))?|Ryzen\s*(?:[3579]\s*)?\d{4}X?(?:3D)?|Xeon\s*(?:Gold|Silver|Platinum|Bronze)?\s*[A-Z]?\d?-?\d{4}\w*|Core\s*i[3579][-\s]?\d{4}\w*)`)
	dedicatedCPURe = regexp.MustCompile(`(?i)dedicated\s+(?:cpu|v?cores?)|100%\s*cpu`)

	ramRe  = regexp.MustCompile(`(?i)([\d,]+(?:\.\d+)?)\s*(GB|MB)\s*(?:RAM|memory|DDR\d)\b`)
	ramRe2 = regexp.MustCompile(`(?i)(?:RAM|memory)\s*[:\-]?\s*([\d,]+(?:\.\d+)?)\s*(GB|MB)\b`)

	diskRe  = regexp.MustCompile(`(?i)([\d,]+(?:\.\d+)?)\s*(GB|TB)\s*(NVMe|SSD|HDD|storage|disk|space)\b`)
	diskRe2 = regexp.MustCompile(`(?i)(NVMe|SSD|HDD)\s*(?:storage|disk|space)?\s*[:\-]?\s*(\d+(?:\.\d+)?)\s*(GB|TB)\b`)

	bandwidthRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(Mbps|Gbps)\b`)
	trafficRe   = regexp.MustCompile(`(?i)([\d,]+(?:\.\d+)?)\s*(TB|GB)\s*(?:bandwidth|traffic|transfer|bw)\b`)
	unmeteredRe = regexp.MustCompile(`(?i)unmetered|unlimited\s+(?:bandwidth|traffic)`)

	locationLabelRe = regexp.MustCompile(`(?i)(?:location|datacenter|data\s*center|dc)\s*[:\-]\s*([A-Z][a-z]+(?:\s[A-Z][a-z]+)?)`)

	couponRe  = regexp.MustCompile(`(?i)(?:promo|coupon|discount|voucher)\s*code\s*[:\-]?\s*([A-Za-z0-9][A-Za-z0-9\-_]{2,29})`)
	couponRe2 = regexp.MustCompile(`(?i)(?:use\s+)?code\s*[:\-]\s*([A-Z0-9][A-Z0-9\-_]{2,29})|code\s+([A-Z][A-Z0-9\-_]{3,29})\b`)
	// "use XMS27NY70FORUM for $35 off" / "enter XMS27NY70FORUM in the Voucher Code field"
	couponUseRe   = regexp.MustCompile(`\buse\s+([A-Z0-9][A-Za-z0-9\-_]{3,29})\s+for\b`)
	couponEnterRe = regexp.MustCompile(`\benter\s+([A-Z0-9][A-Za-z0-9\-_]{3,29})\s+in\b`)

	virtRe = regexp.MustCompile(`(?i)\b(KVM|OpenVZ|LXC|Xen|VMware|Hyper-V)\b`)

	ipv4CountRe   = regexp.MustCompile(`(?i)(\d+)\s*x?\s*ipv4\b|ipv4\s*[:\-]\s*(\d+)`)
	ipv4WordRe    = regexp.MustCompile(`(?i)\bipv4\b`)
	ipv4NegRe     = regexp.MustCompile(`(?i)(?:\bno\s+ipv4\b|without\s+ipv4|ipv4\s*(?:is\s+)?(?:not\s+(?:available|included|supported)|unavailable|coming\s+soon)|ipv4\s*[:\-]\s*(?:no|none|n/a)\b|ipv6[\s-]*only|does\s+not\s+(?:support|include|offer)\s+ipv4|not\s+(?:support|include|offer)(?:ing)?\s+ipv4)`)
	ipv6CountRe   = regexp.MustCompile(`(?i)(\d+)\s*x?\s*ipv6\b|ipv6\s*[:\-]\s*(\d+)\b`)
	ipv6SubnetRe  = regexp.MustCompile(`/(64|48|56)\b`)
	ipv6WordRe    = regexp.MustCompile(`(?i)\bipv6\b|dual[\s-]?stack`)
	ipv6NegRe     = regexp.MustCompile(`(?i)(?:\bno\s+ipv6\b|without\s+ipv6|ipv6\s*(?:is\s+)?(?:not\s+(?:available|included|supported)|unavailable|coming\s+soon|planned)|ipv6\s*[:\-]\s*(?:no|none|n/a)\b|ipv4[\s-]*only|does\s+not\s+(?:support|include|offer)\s+ipv6|not\s+(?:support|include|offer)(?:ing)?\s+ipv6)`)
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
	"France", "United Kingdom", "UK", "Spain", "Italy", "Switzerland",
	"Sweden", "Norway", "Denmark", "Finland", "Ireland", "Belgium",
	"Austria", "Portugal", "Greece", "Hungary", "Croatia", "Estonia",
	"Latvia", "Lithuania", "Iceland", "Slovakia", "Slovenia", "Serbia",
	"Poland", "Czech", "Romania", "Bulgaria", "Turkey", "Uruguay",
	"New Jersey", "Utah", "Texas", "California", "Florida", "Georgia",
	"Kansas", "Missouri", "Illinois", "Ohio", "Michigan", "Minnesota",
	// 与 NodeAtlas 位置库对齐补齐的城市（维尔纽斯/梅登黑德/费城等）。
	"Portland", "Salt Lake", "Tampa", "Detroit",
	"Worcestershire", "Dusseldorf", "Roubaix", "Moscow",
	"Auckland", "Aydin", "Karachi", "Beauharnois",
	"Houston", "San Francisco", "San Diego", "Sacramento",
	"Fremont", "Boston", "Washington", "Philadelphia",
	"Pittsburgh", "Charlotte", "Raleigh", "Nashville",
	"Memphis", "St Louis", "Minneapolis", "Milwaukee",
	"Cleveland", "Columbus", "Cincinnati", "Indianapolis",
	"Tucson", "Albuquerque", "Salt Lake City", "Boise",
	"Reno", "Honolulu", "Anchorage", "Jacksonville",
	"Orlando", "New Orleans", "Oklahoma City", "Austin",
	"San Antonio", "El Paso", "Bend", "Spokane",
	"Calgary", "Edmonton", "Ottawa", "Winnipeg",
	"Quebec City", "Santiago", "Buenos Aires", "Bogota",
	"Lima", "Manchester", "Birmingham", "Edinburgh",
	"Glasgow", "Cardiff", "Hamburg", "Stuttgart",
	"Cologne", "Dortmund", "Rotterdam", "Marseille",
	"Lyon", "Strasbourg", "Gravelines", "Barcelona",
	"Lisbon", "Rome", "Krakow", "Budapest",
	"Athens", "Reykjavik", "Tallinn", "Riga",
	"Vilnius", "Kyiv", "Kiev", "Chisinau",
	"Belgrade", "Zagreb", "Ljubljana", "Bratislava",
	"Saint Petersburg", "Novosibirsk", "Ankara", "Izmir",
	"Dubai", "Doha", "Riyadh", "Tel Aviv",
	"Cairo", "Lagos", "Nairobi", "Cape Town",
	"Bangalore", "Hyderabad", "Pune", "Kolkata",
	"Lahore", "Dhaka", "Kuala Lumpur", "Ho Chi Minh",
	"Hanoi", "Shanghai", "Beijing", "Shenzhen",
	"Guangzhou", "Chengdu", "Wuhan", "Nanjing",
	"Hangzhou", "Macau", "Taichung", "Kaohsiung",
	"Busan", "Nagoya", "Fukuoka", "Brisbane",
	"Adelaide", "Canberra", "Wellington", "Christchurch",
	"Almaty", "Tbilisi", "Yerevan", "Baku",
	"Tashkent", "Colombo", "Kathmandu", "Ulaanbaatar",
	"Baltimore", "Richmond", "Omaha", "Louisville",
	"Fort Worth", "Virginia Beach", "Colorado Springs", "Oakland",
	"Irvine", "Halifax", "Gothenburg", "Geneva",
	"Porto", "Chongqing", "Ho Chi Minh City", "New Delhi",
	"Bengaluru", "Islamabad", "Abu Dhabi", "Jeddah",
	"Jerusalem", "Bishkek", "Durban", "Accra",
	"Casablanca", "Rio de Janeiro", "Guadalajara", "Panama City",
	"San Juan", "Maidenhead",
}

// extractKeywords 从标题+正文提取结构化字段，填入 info 的
// Plan（配置行）/ Price / Coupon。已有值不覆盖。
func extractKeywords(info *OfferInfo, title, text string) {
	full := title + "\n" + text
	if info.Price == "" {
		info.Price = extractPrice(title, text)
	}
	if info.Coupon == "" {
		info.Coupon = extractCoupon(full)
	}
	if info.Plan == "" {
		info.Plan = extractPlan(title, text)
	}
	// 卡片分行字段（提取到才显示）
	full2 := title + "\n" + text
	if info.CPU == "" {
		info.CPU = extractCPUFrom(title, text)
	}
	if info.RAM == "" {
		info.RAM = strings.Replace(extractRAM(full2), "GB RAM", " GB", 1)
		info.RAM = strings.Replace(info.RAM, "MB RAM", " MB", 1)
	}
	if info.Disk == "" {
		info.Disk = spaceUnit(extractDisk(full2))
	}
	if info.Network == "" {
		info.Network = extractBandwidth(full2)
	}
	if info.Virt == "" {
		if m := virtRe.FindString(full2); m != "" {
			info.Virt = strings.ToUpper(m[:1]) + m[1:]
		}
	}
	normalizeIPFields(info)
	if info.IPv4 == "" {
		info.IPv4 = extractIPv4(full2)
	}
	if info.IPv6 == "" {
		info.IPv6 = extractIPv6(full2)
	} else if extractIPv6(full2) == "" && ipv6NegRe.MatchString(full2) {
		info.IPv6 = "" // 正文明确说无 IPv6，AI/旧值不保留
	}
	normalizeIPFields(info)
	if info.Location == "" {
		info.Location = chineseLocation(extractLocation(full2))
	}
	if info.Extras == "" {
		info.Extras = strings.Join(extractExtras(full2), " · ")
	}
	if info.Promo == "" {
		info.Promo = extractPromo(full2)
	}
}

// spaceUnit "20GB NVMe" -> "20 GB NVMe"
func spaceUnit(s string) string {
	s = strings.Replace(s, "GB ", " GB ", 1)
	s = strings.Replace(s, "TB ", " TB ", 1)
	return s
}

// stripIPNegations 去掉否定短语后再判正向命中，避免
// "No IPv6" / "IPv6 not available" 被当成有 IPv6。
func stripIPNegations(text string, neg *regexp.Regexp) string {
	return neg.ReplaceAllString(text, " ")
}

// extractIPv4 提取 IPv4 数量（"1个"/"2个"），明确无 IPv4 或没写返回空。
func extractIPv4(text string) string {
	clean := stripIPNegations(text, ipv4NegRe)
	if m := ipv4CountRe.FindStringSubmatch(clean); m != nil {
		n := m[1]
		if n == "" {
			n = m[2]
		}
		if n != "" && n != "0" {
			return n + "个"
		}
		return ""
	}
	if ipv4WordRe.MatchString(clean) {
		return "1个"
	}
	return ""
}

// extractIPv6 提取 IPv6：子网优先（"/64"），其次数量（"1个"），
// 只写了 IPv6/dual stack 返回"有"；明确无 IPv6 或没写返回空。
func extractIPv6(text string) string {
	clean := stripIPNegations(text, ipv6NegRe)
	if m := ipv6SubnetRe.FindStringSubmatch(clean); m != nil {
		// /64 这类子网写法本身即 IPv6 证据（LET 配置行惯例）
		return "/" + m[1]
	}
	if m := ipv6CountRe.FindStringSubmatch(clean); m != nil {
		n := m[1]
		if n == "" {
			n = m[2]
		}
		if n != "" && n != "0" {
			return n + "个"
		}
		return ""
	}
	if ipv6WordRe.MatchString(clean) {
		return "有"
	}
	return ""
}

// hasIPv6Negation 正文是否明确说无 IPv6（payload 显式发 0 用）。
func hasIPv6Negation(text string) bool {
	return ipv6NegRe.MatchString(text) && extractIPv6(text) == ""
}

// normalizeIPFields 把旧式合并写法拆开：IPv4 字段里的
// "1个 + IPv6" / "1个+IPv6 /64" 拆成 IPv4="1个"、IPv6 独立字段；
// IPv4 字段只有 "IPv6" 时移入 IPv6。
func normalizeIPFields(info *OfferInfo) {
	if info == nil {
		return
	}
	v4 := strings.TrimSpace(info.IPv4)
	if v4 == "" {
		return
	}
	lower := strings.ToLower(v4)
	if !strings.Contains(lower, "ipv6") && !ipv6SubnetRe.MatchString(v4) {
		return
	}
	if info.IPv6 == "" {
		if v6 := extractIPv6(v4); v6 != "" {
			info.IPv6 = v6
		} else {
			info.IPv6 = "有"
		}
	}
	// 去掉 IPv6 部分，剩下的 IPv4 数量保留
	cleaned := v4
	for _, sep := range []string{"+ IPv6", "+IPv6", "& IPv6", "&IPv6", "and IPv6", "IPv6"} {
		if idx := strings.Index(strings.ToLower(cleaned), strings.ToLower(sep)); idx >= 0 {
			cleaned = strings.TrimSpace(cleaned[:idx])
			break
		}
	}
	cleaned = strings.Trim(cleaned, " +&/·,-")
	if strings.EqualFold(cleaned, "ipv4") {
		cleaned = "1个"
	}
	info.IPv4 = cleaned
}

// ipCount 把 "1个"/"2个"/"/64"/"有" 转成计数；空返回 nil（未知不发）。
func ipCount(s string) *int {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	n := 1
	if m := regexp.MustCompile(`^(\d+)`).FindStringSubmatch(s); m != nil {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 {
			n = v
		}
	}
	return &n
}

var locationChinese = map[string]string{
	"France": "法国", "Canada": "加拿大", "Germany": "德国", "Netherlands": "荷兰",
	"United Kingdom": "英国", "UK": "英国", "Japan": "日本", "Korea": "韩国",
	"Australia": "澳大利亚", "Spain": "西班牙", "Italy": "意大利", "Switzerland": "瑞士",
	"Sweden": "瑞典", "Norway": "挪威", "Denmark": "丹麦", "Finland": "芬兰",
	"Ireland": "爱尔兰", "Belgium": "比利时", "Austria": "奥地利", "Poland": "波兰",
	"Romania": "罗马尼亚", "Bulgaria": "保加利亚", "Turkey": "土耳其", "India": "印度",
	"Frankfurt": "法兰克福", "Amsterdam": "阿姆斯特丹", "London": "伦敦", "Paris": "巴黎",
	"Tokyo": "东京", "Singapore": "新加坡", "Hong Kong": "香港", "Los Angeles": "洛杉矶",
	"New York": "纽约", "Toronto": "多伦多", "Montreal": "蒙特利尔", "Sydney": "悉尼",
	"Seoul": "首尔", "Taipei": "台北", "Osaka": "大阪", "Istanbul": "伊斯坦布尔",
	"San Jose": "圣何塞", "Seattle": "西雅图", "Chicago": "芝加哥",
	"Dallas": "达拉斯", "Miami": "迈阿密", "Portland": "波特兰",
	"Salt Lake": "盐湖城", "Tampa": "坦帕", "Detroit": "底特律",
	"Ashburn": "阿什本", "Atlanta": "亚特兰大", "Buffalo": "布法罗",
	"Phoenix": "凤凰城", "Melbourne": "墨尔本", "Mumbai": "孟买",
	"Worcestershire": "伍斯特郡", "Dusseldorf": "杜塞尔多夫", "Falkenstein": "法尔肯施泰因",
	"Roubaix": "鲁贝", "Sofia": "索菲亚", "Moscow": "莫斯科",
	"Vancouver": "温哥华", "Auckland": "奥克兰", "Johannesburg": "约翰内斯堡",
	"Aydin": "艾登", "Karachi": "卡拉奇", "Dublin": "都柏林",
	"Beauharnois": "博阿努瓦", "Helsinki": "赫尔辛基", "Stockholm": "斯德哥尔摩",
	"Zurich": "苏黎世", "Vienna": "维也纳", "Denver": "丹佛",
	"Las Vegas": "拉斯维加斯", "Houston": "休斯敦", "San Francisco": "旧金山",
	"San Diego": "圣迭戈", "Sacramento": "萨克拉门托", "Fremont": "弗里蒙特",
	"Boston": "波士顿", "Washington": "华盛顿", "Philadelphia": "费城",
	"Pittsburgh": "匹兹堡", "Charlotte": "夏洛特", "Raleigh": "罗利",
	"Nashville": "纳什维尔", "Memphis": "孟菲斯", "Kansas City": "堪萨斯城",
	"St Louis": "圣路易斯", "Minneapolis": "明尼阿波利斯", "Milwaukee": "密尔沃基",
	"Cleveland": "克利夫兰", "Columbus": "哥伦布", "Cincinnati": "辛辛那提",
	"Indianapolis": "印第安纳波利斯", "Tucson": "图森", "Albuquerque": "阿尔伯克基",
	"Salt Lake City": "盐湖城", "Boise": "博伊西", "Reno": "里诺",
	"Honolulu": "檀香山", "Anchorage": "安克雷奇", "Jacksonville": "杰克逊维尔",
	"Orlando": "奥兰多", "New Orleans": "新奥尔良", "Oklahoma City": "俄克拉荷马城",
	"Austin": "奥斯汀", "San Antonio": "圣安东尼奥", "El Paso": "埃尔帕索",
	"Bend": "本德", "Spokane": "斯波坎", "Calgary": "卡尔加里",
	"Edmonton": "埃德蒙顿", "Ottawa": "渥太华", "Winnipeg": "温尼伯",
	"Quebec City": "魁北克市", "Mexico City": "墨西哥城", "Sao Paulo": "圣保罗",
	"Santiago": "圣地亚哥", "Buenos Aires": "布宜诺斯艾利斯", "Bogota": "波哥大",
	"Lima": "利马", "Manchester": "曼彻斯特", "Birmingham": "伯明翰",
	"Edinburgh": "爱丁堡", "Glasgow": "格拉斯哥", "Cardiff": "卡迪夫",
	"Berlin": "柏林", "Munich": "慕尼黑", "Hamburg": "汉堡",
	"Nuremberg": "纽伦堡", "Stuttgart": "斯图加特", "Cologne": "科隆",
	"Dortmund": "多特蒙德", "Rotterdam": "鹿特丹", "Brussels": "布鲁塞尔",
	"Luxembourg": "卢森堡", "Marseille": "马赛", "Lyon": "里昂",
	"Strasbourg": "斯特拉斯堡", "Gravelines": "格拉沃利讷", "Madrid": "马德里",
	"Barcelona": "巴塞罗那", "Lisbon": "里斯本", "Milan": "米兰",
	"Rome": "罗马", "Warsaw": "华沙", "Krakow": "克拉科夫",
	"Prague": "布拉格", "Budapest": "布达佩斯", "Bucharest": "布加勒斯特",
	"Athens": "雅典", "Copenhagen": "哥本哈根", "Oslo": "奥斯陆",
	"Reykjavik": "雷克雅未克", "Tallinn": "塔林", "Riga": "里加",
	"Vilnius": "维尔纽斯", "Kyiv": "基辅", "Kiev": "基辅",
	"Chisinau": "基希讷乌", "Belgrade": "贝尔格莱德", "Zagreb": "萨格勒布",
	"Ljubljana": "卢布尔雅那", "Bratislava": "布拉迪斯拉发", "Saint Petersburg": "圣彼得堡",
	"Novosibirsk": "新西伯利亚", "Ankara": "安卡拉", "Izmir": "伊兹密尔",
	"Bursa": "布尔萨", "Dubai": "迪拜", "Doha": "多哈",
	"Riyadh": "利雅得", "Tel Aviv": "特拉维夫", "Cairo": "开罗",
	"Lagos": "拉各斯", "Nairobi": "内罗毕", "Cape Town": "开普敦",
	"Delhi": "德里", "Bangalore": "班加罗尔", "Chennai": "钦奈",
	"Hyderabad": "海得拉巴", "Pune": "浦那", "Kolkata": "加尔各答",
	"Lahore": "拉合尔", "Dhaka": "达卡", "Bangkok": "曼谷",
	"Kuala Lumpur": "吉隆坡", "Jakarta": "雅加达", "Manila": "马尼拉",
	"Ho Chi Minh": "胡志明市", "Hanoi": "河内", "Shanghai": "上海",
	"Beijing": "北京", "Shenzhen": "深圳", "Guangzhou": "广州",
	"Chengdu": "成都", "Wuhan": "武汉", "Nanjing": "南京",
	"Hangzhou": "杭州", "Macau": "澳门", "Taichung": "台中",
	"Kaohsiung": "高雄", "Busan": "釜山", "Nagoya": "名古屋",
	"Fukuoka": "福冈", "Perth": "珀斯", "Brisbane": "布里斯班",
	"Adelaide": "阿德莱德", "Canberra": "堪培拉", "Wellington": "惠灵顿",
	"Christchurch": "基督城", "Almaty": "阿拉木图", "Tbilisi": "第比利斯",
	"Yerevan": "埃里温", "Baku": "巴库", "Tashkent": "塔什干",
	"Colombo": "科伦坡", "Kathmandu": "加德满都", "Ulaanbaatar": "乌兰巴托",
	"Baltimore": "巴尔的摩", "Richmond": "里士满", "Omaha": "奥马哈",
	"Louisville": "路易斯维尔", "Fort Worth": "沃思堡", "Virginia Beach": "弗吉尼亚海滩",
	"Colorado Springs": "科罗拉多斯普林斯", "Oakland": "奥克兰", "Irvine": "尔湾",
	"Halifax": "哈利法克斯", "Gothenburg": "哥德堡", "Geneva": "日内瓦",
	"Porto": "波尔图", "Chongqing": "重庆", "Ho Chi Minh City": "胡志明市",
	"New Delhi": "新德里", "Bengaluru": "班加罗尔", "Islamabad": "伊斯兰堡",
	"Abu Dhabi": "阿布扎比", "Jeddah": "吉达", "Jerusalem": "耶路撒冷",
	"Bishkek": "比什凯克", "Durban": "德班", "Accra": "阿克拉",
	"Casablanca": "卡萨布兰卡", "Rio de Janeiro": "里约热内卢", "Guadalajara": "瓜达拉哈拉",
	"Panama City": "巴拿马城", "San Juan": "圣胡安", "Maidenhead": "梅登黑德",
}

// chineseLocation 地点名转中文（未知保留英文）。
func chineseLocation(loc string) string {
	if loc == "" {
		return ""
	}
	parts := strings.Split(loc, " / ")
	for i, p := range parts {
		if zh, ok := locationChinese[strings.TrimSpace(p)]; ok {
			parts[i] = zh
		}
	}
	return strings.Join(parts, " / ")
}

var (
	firstYearPriceRe  = regexp.MustCompile(`(?i)first year\s*(?:is\s+|price\s*(?:is\s+)?|[:\-]\s*)?([$€£¥]\s?\d+(?:\.\d{1,2})?)`)
	firstYearPriceRe2 = regexp.MustCompile(`(?i)([$€£¥]\s?\d+(?:\.\d{1,2})?)[^.\n]{0,40}first year`)
)

// extractPrice 价格提取：多套餐首年价优先（标题/正文 first year 价格并列标注），
// 否则取首个带周期价格，再退到普通价格。
func extractPrice(title, text string) string {
	full := title + "\n" + text
	var firstYear []string
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{firstYearPriceRe, firstYearPriceRe2} {
		for _, m := range re.FindAllStringSubmatch(full, -1) {
			p := strings.ReplaceAll(strings.TrimSpace(m[1]), " ", "")
			if !seen[p] {
				seen[p] = true
				firstYear = append(firstYear, p)
			}
		}
	}
	price := ""
	if len(firstYear) > 0 {
		if len(firstYear) > 3 {
			firstYear = firstYear[:3]
		}
		price = strings.Join(firstYear, " / ") + "（首年）"
	} else {
		price = strings.TrimSpace(priceWithPeriodRe.FindString(full))
		if price == "" {
			price = strings.TrimSpace(pricePlainRe.FindString(full))
		}
		if price == "" {
			return ""
		}
	}
	var notes []string
	if m := discountRe.FindStringSubmatch(full); m != nil {
		notes = append(notes, m[1]+"% OFF")
	}
	if len(firstYear) == 0 {
		if notRecurringRe.MatchString(full) {
			notes = append(notes, "首期优惠，续费原价")
		} else if recurringRe.MatchString(full) {
			notes = append(notes, "续费同价")
		}
	}
	if len(notes) > 0 {
		price += "（" + strings.Join(notes, "，") + "）"
	}
	return price
}

// couponBlacklist 不是优惠码的英文普通词（"Voucher Code field" 误抓 field）。
var couponBlacklist = map[string]bool{
	"field": true, "needed": true, "here": true, "below": true, "above": true,
	"valid": true, "expires": true, "expiry": true, "required": true,
	"applies": true, "apply": true, "will": true, "wont": true, "this": true,
	"that": true, "your": true, "with": true, "from": true, "only": true,
	"total": true, "calculator": true, "redemption": true, "checkout": true,
	"during": true, "before": true, "after": true, "when": true, "then": true,
}

// validCoupon 优惠码须像码：含数字，或全大写字母（XMAS），或含 -/_；
// 普通英文词（field/needed）拒绝。
func validCoupon(code string) bool {
	if len(code) < 3 || couponBlacklist[strings.ToLower(code)] {
		return false
	}
	hasDigit, allCaps := false, true
	for _, r := range code {
		if r >= '0' && r <= '9' {
			hasDigit = true
		}
		if r >= 'a' && r <= 'z' {
			allCaps = false
		}
	}
	return hasDigit || allCaps || strings.ContainsAny(code, "-_")
}

func extractCoupon(text string) string {
	type cand struct {
		pos  int
		code string
	}
	var cands []cand
	for _, re := range []*regexp.Regexp{couponRe, couponRe2, couponUseRe, couponEnterRe} {
		for _, loc := range re.FindAllStringSubmatchIndex(text, -1) {
			for g := 1; g*2 < len(loc); g++ {
				if loc[g*2] >= 0 {
					cands = append(cands, cand{loc[0], text[loc[g*2]:loc[g*2+1]]})
					break
				}
			}
		}
	}
	for i := 1; i < len(cands); i++ {
		for j := i; j > 0 && cands[j].pos < cands[j-1].pos; j-- {
			cands[j], cands[j-1] = cands[j-1], cands[j]
		}
	}
	for _, c := range cands {
		if validCoupon(c.code) {
			return c.code
		}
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
	extras := extractExtras(full)
	var ipParts []string
	if extractIPv4(full) != "" {
		ipParts = append(ipParts, "IPv4")
	}
	if v6 := extractIPv6(full); v6 != "" {
		if strings.HasPrefix(v6, "/") {
			ipParts = append(ipParts, "IPv6 "+v6)
		} else {
			ipParts = append(ipParts, "IPv6")
		}
	}
	if len(ipParts) > 0 {
		extras = append([]string{strings.Join(ipParts, "+")}, extras...)
	}
	if len(extras) > 0 {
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
		return normalizeRAM(strings.ReplaceAll(m[1], ",", ""), m[2])
	}
	if m := ramRe2.FindStringSubmatch(text); m != nil {
		return normalizeRAM(strings.ReplaceAll(m[1], ",", ""), m[2])
	}
	return ""
}

// normalizeRAM 把 4096MB 这类写法换算成 GB（整除 1024 时）。
func normalizeRAM(amount, unit string) string {
	if strings.EqualFold(unit, "MB") {
		if f, err := strconv.ParseFloat(amount, 64); err == nil && f >= 1024 {
			if gb := f / 1024; gb == float64(int64(gb)) {
				return strconv.FormatInt(int64(gb), 10) + "GB RAM"
			}
		}
	}
	return amount + strings.ToUpper(unit) + " RAM"
}

func extractDisk(text string) string {
	if m := slashConfigRe.FindStringSubmatch(text); m != nil {
		return m[3] + "GB 硬盘"
	}
	if m := diskRe.FindStringSubmatch(text); m != nil {
		return strings.ReplaceAll(m[1], ",", "") + strings.ToUpper(m[2]) + " " + normalizeDiskType(m[3])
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
		parts = append(parts, strings.ReplaceAll(m[1], ",", "")+" "+strings.ToUpper(m[2])+" 流量")
	}
	return strings.Join(parts, " · ")
}

// countryCities 国家名对应的已知城市：城市已出现时不再重复显示国家。
var countryCities = map[string][]string{
	"Argentina":            {"Buenos Aires"},
	"Armenia":              {"Yerevan"},
	"Australia":            {"Adelaide", "Brisbane", "Canberra", "Melbourne", "Perth", "Sydney"},
	"Austria":              {"Vienna"},
	"Azerbaijan":           {"Baku"},
	"Bangladesh":           {"Dhaka"},
	"Belgium":              {"Brussels"},
	"Brazil":               {"Rio de Janeiro", "Sao Paulo"},
	"Bulgaria":             {"Sofia"},
	"Canada":               {"Beauharnois", "Calgary", "Edmonton", "Halifax", "Montreal", "Ottawa", "Quebec City", "Toronto", "Vancouver", "Winnipeg"},
	"Chile":                {"Santiago"},
	"China":                {"Beijing", "Chengdu", "Chongqing", "Guangzhou", "Hangzhou", "Nanjing", "Shanghai", "Shenzhen", "Wuhan"},
	"Colombia":             {"Bogota"},
	"Croatia":              {"Zagreb"},
	"Czechia":              {"Prague"},
	"Denmark":              {"Copenhagen"},
	"Egypt":                {"Cairo"},
	"Estonia":              {"Tallinn"},
	"Finland":              {"Helsinki"},
	"France":               {"Gravelines", "Lyon", "Marseille", "Paris", "Roubaix", "Strasbourg"},
	"Georgia":              {"Tbilisi"},
	"Germany":              {"Berlin", "Cologne", "Dortmund", "Dusseldorf", "Falkenstein", "Frankfurt", "Hamburg", "Munich", "Nuremberg", "Stuttgart"},
	"Ghana":                {"Accra"},
	"Greece":               {"Athens"},
	"Hong Kong":            {"Hong Kong"},
	"Hungary":              {"Budapest"},
	"Iceland":              {"Reykjavik"},
	"India":                {"Bangalore", "Bengaluru", "Chennai", "Delhi", "Hyderabad", "Kolkata", "Mumbai", "New Delhi", "Pune"},
	"Indonesia":            {"Jakarta"},
	"Ireland":              {"Dublin"},
	"Israel":               {"Jerusalem", "Tel Aviv"},
	"Italy":                {"Milan", "Rome"},
	"Japan":                {"Fukuoka", "Nagoya", "Osaka", "Tokyo"},
	"Kazakhstan":           {"Almaty"},
	"Kenya":                {"Nairobi"},
	"Kyrgyzstan":           {"Bishkek"},
	"Latvia":               {"Riga"},
	"Lithuania":            {"Vilnius"},
	"Luxembourg":           {"Luxembourg"},
	"Macau":                {"Macau"},
	"Malaysia":             {"Kuala Lumpur"},
	"Mexico":               {"Guadalajara", "Mexico City"},
	"Moldova":              {"Chisinau"},
	"Mongolia":             {"Ulaanbaatar"},
	"Morocco":              {"Casablanca"},
	"Nepal":                {"Kathmandu"},
	"Netherlands":          {"Amsterdam", "Rotterdam"},
	"New Zealand":          {"Auckland", "Christchurch", "Wellington"},
	"Nigeria":              {"Lagos"},
	"Norway":               {"Oslo"},
	"Pakistan":             {"Islamabad", "Karachi", "Lahore"},
	"Panama":               {"Panama City"},
	"Peru":                 {"Lima"},
	"Philippines":          {"Manila"},
	"Poland":               {"Krakow", "Warsaw"},
	"Portugal":             {"Lisbon", "Porto"},
	"Puerto Rico":          {"San Juan"},
	"Qatar":                {"Doha"},
	"Romania":              {"Bucharest"},
	"Russia":               {"Moscow", "Novosibirsk", "Saint Petersburg"},
	"Saudi Arabia":         {"Jeddah", "Riyadh"},
	"Serbia":               {"Belgrade"},
	"Singapore":            {"Singapore"},
	"Slovakia":             {"Bratislava"},
	"Slovenia":             {"Ljubljana"},
	"South Africa":         {"Cape Town", "Durban", "Johannesburg"},
	"South Korea":          {"Busan", "Seoul"},
	"Spain":                {"Barcelona", "Madrid"},
	"Sri Lanka":            {"Colombo"},
	"Sweden":               {"Gothenburg", "Stockholm"},
	"Switzerland":          {"Geneva", "Zurich"},
	"Taiwan":               {"Kaohsiung", "Taichung", "Taipei"},
	"Thailand":             {"Bangkok"},
	"Turkey":               {"Ankara", "Aydin", "Bursa", "Istanbul", "Izmir"},
	"UK":                   {"Birmingham", "Cardiff", "Edinburgh", "Glasgow", "London", "Maidenhead", "Manchester", "Worcestershire"},
	"US":                   {"Albuquerque", "Anchorage", "Ashburn", "Atlanta", "Austin", "Baltimore", "Bend", "Boise", "Boston", "Buffalo", "Charlotte", "Chicago", "Cincinnati", "Cleveland", "Colorado Springs", "Columbus", "Dallas", "Denver", "Detroit", "El Paso", "Fort Worth", "Fremont", "Honolulu", "Houston", "Indianapolis", "Irvine", "Jacksonville", "Kansas City", "Las Vegas", "Los Angeles", "Louisville", "Memphis", "Miami", "Milwaukee", "Minneapolis", "Nashville", "New Orleans", "New York", "Oakland", "Oklahoma City", "Omaha", "Orlando", "Philadelphia", "Phoenix", "Pittsburgh", "Portland", "Raleigh", "Reno", "Richmond", "Sacramento", "Salt Lake", "Salt Lake City", "San Antonio", "San Diego", "San Francisco", "San Jose", "Seattle", "Spokane", "St Louis", "Tampa", "Tucson", "Virginia Beach", "Washington"},
	"USA":                  {"Albuquerque", "Anchorage", "Ashburn", "Atlanta", "Austin", "Baltimore", "Bend", "Boise", "Boston", "Buffalo", "Charlotte", "Chicago", "Cincinnati", "Cleveland", "Colorado Springs", "Columbus", "Dallas", "Denver", "Detroit", "El Paso", "Fort Worth", "Fremont", "Honolulu", "Houston", "Indianapolis", "Irvine", "Jacksonville", "Kansas City", "Las Vegas", "Los Angeles", "Louisville", "Memphis", "Miami", "Milwaukee", "Minneapolis", "Nashville", "New Orleans", "New York", "Oakland", "Oklahoma City", "Omaha", "Orlando", "Philadelphia", "Phoenix", "Pittsburgh", "Portland", "Raleigh", "Reno", "Richmond", "Sacramento", "Salt Lake", "Salt Lake City", "San Antonio", "San Diego", "San Francisco", "San Jose", "Seattle", "Spokane", "St Louis", "Tampa", "Tucson", "Virginia Beach", "Washington"},
	"Ukraine":              {"Kiev", "Kyiv"},
	"United Arab Emirates": {"Abu Dhabi", "Dubai"},
	"United Kingdom":       {"Birmingham", "Cardiff", "Edinburgh", "Glasgow", "London", "Maidenhead", "Manchester", "Worcestershire"},
	"United States":        {"Albuquerque", "Anchorage", "Ashburn", "Atlanta", "Austin", "Baltimore", "Bend", "Boise", "Boston", "Buffalo", "Charlotte", "Chicago", "Cincinnati", "Cleveland", "Colorado Springs", "Columbus", "Dallas", "Denver", "Detroit", "El Paso", "Fort Worth", "Fremont", "Honolulu", "Houston", "Indianapolis", "Irvine", "Jacksonville", "Kansas City", "Las Vegas", "Los Angeles", "Louisville", "Memphis", "Miami", "Milwaukee", "Minneapolis", "Nashville", "New Orleans", "New York", "Oakland", "Oklahoma City", "Omaha", "Orlando", "Philadelphia", "Phoenix", "Pittsburgh", "Portland", "Raleigh", "Reno", "Richmond", "Sacramento", "Salt Lake", "Salt Lake City", "San Antonio", "San Diego", "San Francisco", "San Jose", "Seattle", "Spokane", "St Louis", "Tampa", "Tucson", "Virginia Beach", "Washington"},
	"Uzbekistan":           {"Tashkent"},
	"Vietnam":              {"Hanoi", "Ho Chi Minh", "Ho Chi Minh City"},
}

// locationsIn 按出现顺序提取文本中全部已知地点（去重，国家被其城市覆盖时省略）。
func locationsIn(text string) []string {
	type hit struct {
		pos  int
		name string
	}
	var hits []hit
	seen := map[string]bool{}
	for _, known := range knownLocations {
		if seen[known] {
			continue
		}
		re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(known) + `\b`)
		if loc := re.FindStringIndex(text); loc != nil {
			seen[known] = true
			hits = append(hits, hit{loc[0], known})
		}
	}
	// 按出现位置排序
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0 && hits[j].pos < hits[j-1].pos; j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	var out []string
	for _, h := range hits {
		covered := false
		for _, city := range countryCities[h.name] {
			if city != h.name && seen[city] {
				covered = true
				break
			}
		}
		if !covered {
			out = append(out, h.name)
		}
	}
	return out
}

var locationLabelStartRe = regexp.MustCompile(`(?i)(?:location|datacenter|data\s*center|dc)\s*[:\-]`)

// extractLocation 提取全部地点并列显示（如 France / Canada）。
// 优先取 Location: 标签后的片段（顺序以标签处为准），否则扫全文。
func extractLocation(text string) string {
	if idx := locationLabelStartRe.FindStringIndex(text); idx != nil {
		seg := text[idx[1]:]
		if end := strings.IndexAny(seg, "\n.|"); end >= 0 {
			seg = seg[:end]
		}
		if locs := locationsIn(seg); len(locs) > 0 {
			return strings.Join(locs, " / ")
		}
		// 标签后是未知地名：两词地名保留（如 "Location: Isle of Man" 取前两词不适用，跳过）
		if m := locationLabelRe.FindStringSubmatch(text); m != nil {
			loc := strings.TrimSpace(m[1])
			if strings.Contains(loc, " ") {
				return loc
			}
		}
	}
	locs := locationsIn(text)
	return strings.Join(locs, " / ")
}

// genericTitleWords 标题首词若为营销通用词，不认作商家名。
var genericTitleWords = map[string]bool{
	"black": true, "cyber": true, "new": true, "cheap": true, "best": true,
	"summer": true, "winter": true, "christmas": true, "flash": true,
	"special": true, "limited": true, "exclusive": true, "vps": true,
	"kvm": true, "dedicated": true, "cloud": true, "hosting": true,
	"sale": true, "deal": true, "deals": true, "offer": true, "offers": true,
	"mega": true, "super": true, "get": true, "up": true, "the": true,
	"our": true, "introducing": true, "announcing": true, "holiday": true,
	"spring": true, "autumn": true, "fall": true, "year": true,
	"anniversary": true, "birthday": true, "grand": true, "opening": true,
	"pre": true, "early": true, "final": true, "last": true, "only": true,
	"free": true, "premium": true, "budget": true, "affordable": true,
	"fast": true, "powerful": true, "reliable": true, "managed": true,
	"unmanaged": true, "shared": true, "reseller": true, "web": true,
	"server": true, "servers": true, "storage": true, "gpu": true,
}

// brandSuffixWords 商家名第二词常见后缀（Godlike Host 这类两词品牌）。
var brandSuffixWords = map[string]bool{
	"host": true, "hosting": true, "cloud": true, "servers": true,
	"server": true, "networks": true, "network": true, "solutions": true,
	"systems": true, "labs": true, "node": true, "byte": true,
	"hosts": true, "data": true, "tech": true, "digital": true,
}

// extractMerchant 商家名优先取标题首段品牌名（如 PetroSky），
// 标题首词为营销通用词时回退发帖账号名。
func extractMerchant(title, author string) string {
	t := strings.TrimSpace(title)
	// 去掉 [Summer Sale] 之类前置标签
	for strings.HasPrefix(t, "[") {
		if end := strings.Index(t, "]"); end >= 0 {
			t = strings.TrimSpace(t[end+1:])
		} else {
			break
		}
	}
	// 取第一段（| / – / — / " - " / : 分隔）
	seg := t
	for _, sep := range []string{"|", "–", "—", " - ", ":"} {
		if idx := strings.Index(seg, sep); idx >= 0 {
			seg = seg[:idx]
		}
	}
	words := strings.Fields(strings.TrimSpace(seg))
	if len(words) == 0 {
		return author
	}
	first := strings.Trim(words[0], ".,!()\"'")
	if first == "" || genericTitleWords[strings.ToLower(first)] {
		return author
	}
	// 品牌词须首字母大写且不含数字/价格符号
	r := []rune(first)
	if r[0] < 'A' || r[0] > 'Z' || strings.ContainsAny(first, "$€£0123456789") {
		return author
	}
	// 两词品牌：首词为普通首字母大写（非 CamelCase/全大写）且第二词为品牌后缀
	isCamelOrCaps := false
	for _, c := range r[1:] {
		if c >= 'A' && c <= 'Z' {
			isCamelOrCaps = true
		}
	}
	if !isCamelOrCaps && len(words) > 1 {
		second := strings.Trim(words[1], ".,!()\"'")
		if brandSuffixWords[strings.ToLower(second)] {
			return first + " " + second
		}
	}
	return first
}

// extractExtras 提取高频附加字段（79 帖样本统计：IPv4 81%、DDoS 44%、
// 快照/备份 44%、付款 54%、面板 31%、退款 29%），提取到才显示。
func extractExtras(text string) []string {
	var extras []string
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

// promoPatterns 促销活动词 -> 中文标记（黑色星期五类信息也要抓到推送里）。
var promoPatterns = []struct {
	re    *regexp.Regexp
	label string
}{
	{regexp.MustCompile(`(?i)black\s*friday`), "黑色星期五"},
	{regexp.MustCompile(`(?i)cyber\s*monday`), "网络星期一"},
	{regexp.MustCompile(`(?i)flash\s*(sale|drop|deal)`), "限时抢购"},
	{regexp.MustCompile(`(?i)christmas|xmas`), "圣诞促销"},
	{regexp.MustCompile(`(?i)new\s*year`), "新年促销"},
	{regexp.MustCompile(`(?i)year[-\s]*end\s*sale`), "年末促销"},
	{regexp.MustCompile(`(?i)anniversary\s*sale`), "周年庆"},
	{regexp.MustCompile(`(?i)summer\s*sale`), "夏季促销"},
	{regexp.MustCompile(`(?i)winter\s*sale`), "冬季促销"},
	{regexp.MustCompile(`(?i)double\s*11|11\.11`), "双11"},
	{regexp.MustCompile(`(?i)halloween`), "万圣节促销"},
	{regexp.MustCompile(`(?i)valentine`), "情人节促销"},
}

// extractPromo 提取促销活动标记，多个用 · 连接，无则空。
func extractPromo(text string) string {
	var labels []string
	for _, p := range promoPatterns {
		if p.re.MatchString(text) {
			labels = append(labels, p.label)
		}
	}
	return strings.Join(labels, " · ")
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
