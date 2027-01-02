package bot

import (
	"strings"
	"testing"
)

func TestExtractKeywordsRealisticOffer(t *testing.T) {
	title := "Godlike Host - KVM VPS from $2/mo - EPYC 75F3 / Ryzen 9950X3D - 50% OFF"
	text := `Special offer in Frankfurt, Germany!
2 vCPU AMD EPYC 7543
4 GB RAM
60 GB NVMe SSD storage
1 Gbps port, 5 TB bandwidth
KVM virtualization
Use promo code: LET50OFF for 50% discount
Order now: https://host.test/cart.php?pid=3
Only $24/year, renews at same price.`
	info := &OfferInfo{}
	extractKeywords(info, title, text)
	if !strings.HasPrefix(info.Price, "$2/mo") {
		t.Errorf("价格应优先带周期: %s", info.Price)
	}
	if info.Coupon != "LET50OFF" {
		t.Errorf("优惠码提取错误: %s", info.Coupon)
	}
	for _, want := range []string{"2 vCore", "EPYC 7543", "4GB RAM", "60GB NVMe", "1 Gbps", "5 TB 流量", "Frankfurt", "KVM"} {
		if !strings.Contains(info.Plan, want) {
			t.Errorf("套餐行应含 %s，得到 %s", want, info.Plan)
		}
	}
}

func TestExtractKeywordsVariants(t *testing.T) {
	cases := []struct {
		name, title, text, price, coupon, planHas string
	}{
		{
			"欧元月付 OpenVZ", "Cheap VPS €3.99/month",
			"1 CPU core, 1GB memory, 20GB SSD, 100 Mbps unmetered bandwidth, OpenVZ, Location: Amsterdam. Coupon code WELCOME10",
			"€3.99/month", "WELCOME10", "1 vCore",
		},
		{
			"内存硬盘反写", "VPS deal",
			"RAM: 8 GB, NVMe: 160 GB, 4 cores Ryzen 9 9950X, Tokyo datacenter, $7.50/mo",
			"$7.50/mo", "", "8GB RAM",
		},
		{
			"无关键信息", "Hello everyone",
			"We are happy to announce our new website. Stay tuned for updates.",
			"", "", "",
		},
	}
	for _, c := range cases {
		info := &OfferInfo{}
		extractKeywords(info, c.title, c.text)
		if info.Price != c.price || info.Coupon != c.coupon {
			t.Errorf("%s: price=%q coupon=%q，期望 %q/%q", c.name, info.Price, info.Coupon, c.price, c.coupon)
		}
		if c.planHas != "" && !strings.Contains(info.Plan, c.planHas) {
			t.Errorf("%s: 套餐行应含 %s，得到 %s", c.name, c.planHas, info.Plan)
		}
		if c.name == "无关键信息" && info.Plan != "" {
			t.Errorf("无关键信息不应拼套餐行，得到 %s", info.Plan)
		}
	}
	// 反写样例的其余字段
	info := &OfferInfo{}
	extractKeywords(info, "VPS deal", "RAM: 8 GB, NVMe: 160 GB, 4 cores Ryzen 9 9950X, Tokyo datacenter, $7.50/mo")
	for _, want := range []string{"160GB NVMe", "4 vCore", "Ryzen 9 9950X", "Tokyo"} {
		if !strings.Contains(info.Plan, want) {
			t.Errorf("套餐行应含 %s，得到 %s", want, info.Plan)
		}
	}
}

func TestFallbackInfoStructuredMessage(t *testing.T) {
	post := Post{Title: "ExampleHost Frankfurt KVM $12/year", Author: "ExampleHost",
		URL: "https://lowendtalk.com/discussion/1/x"}
	detail := &Detail{
		Text:  "2 vCPU, 2 GB RAM, 40 GB NVMe, 1 Gbps, 3 TB traffic in Frankfurt. Promo code: LET2026",
		Links: []string{"https://host.test/cart.php?pid=1"},
	}
	info := fallbackInfo(post, detail)
	msg := FormatMessage(post, info)
	for _, want := range []string{"🔥 <b>", "CPU：2 vCore", "内存：2 GB", "存储：40 GB NVMe", "地点：法兰克福", "价格：$12/year", "优惠码：<code>LET2026</code>", ">购买链接</a>", ">帖子链接</a>"} {
		if !strings.Contains(msg, want) {
			t.Errorf("推送格式应含 %s，得到:\n%s", want, msg)
		}
	}
}

// 真实样本片段（2026-12-30 收集 79 帖统计后脱敏截取）
func TestExtractKeywordsRealSamples(t *testing.T) {
	cases := []struct {
		name, title, text, price, coupon string
		planHas                          []string
	}{
		{"欧元后缀+斜杠配置", "[Summer Sale] VPS 9.99€/yr | 24.99€/yr 3vCPU/6GB/100GB NVME | Xeon Gold",
			"1 IPv4 + 1 IPv6 IP address, DDoS protection included, Location: Frankfurt", "9.99€/yr", "",
			[]string{"6GB RAM", "100GB", "IPv4+IPv6", "DDoS防护", "Frankfurt"}},
		{"裸code+续费", "MAM-JAHN | Frankfurt DE | EPYC KVM €32/yr | code LET10",
			"2 vCPUs, AMD EPYC Milan, 4 GB RAM, 60 GB NVMe, 10TB Bandwidth. Do prices renew the same? Yes, recurring.", "€32/yr", "LET10",
			[]string{"EPYC Milan", "10 TB 流量"}},
		{"季度价+快照", "[oidisk] 250 GB $6/qtr, 1 TB $10/qtr",
			"4 snapshots, free offsite backups, PayPal and crypto accepted, no setup fee", "$6/qtr", "",
			[]string{"4个快照", "免安装费", "付款:paypal/crypto"}},
		{"折扣首期", "VPS from $4.99/mo – 30% OFF",
			"code BFLET30. First payment only. The code is not recurring, renewals billed at regular price.", "$4.99/mo", "BFLET30",
			[]string{}},
	}
	for _, c := range cases {
		info := &OfferInfo{}
		extractKeywords(info, c.title, c.text)
		if !strings.HasPrefix(info.Price, c.price) {
			t.Errorf("%s: price=%q 期望前缀 %q", c.name, info.Price, c.price)
		}
		if info.Coupon != c.coupon {
			t.Errorf("%s: coupon=%q 期望 %q", c.name, info.Coupon, c.coupon)
		}
		for _, want := range c.planHas {
			if !strings.Contains(info.Plan, want) {
				t.Errorf("%s: 套餐行应含 %s，得到 %s", c.name, want, info.Plan)
			}
		}
	}
	if !hasOfferKeywords("New drop: 2 vCPU 4GB RAM $7/yr, code FLASH7") {
		t.Error("配置回帖应判定含关键词")
	}
	if hasOfferKeywords("Thanks for the giveaway! Merry Christmas everyone") {
		t.Error("闲聊回复不应判定含关键词")
	}
}

// Lang 2026-12-30 真实推送回归：商家误抓账号名 Skylight、地点漏 France
func TestFallbackInfoPetroSkySample(t *testing.T) {
	post := Post{
		Title:  "PetroSky New Year Promo | KVM VPS 25% OFF | Canada & France | from $5.24/mo",
		Author: "Skylight",
		URL:    "https://lowendtalk.com/discussion/1/petrosky",
	}
	detail := &Detail{Text: `Hello community! In the New Year promo, PetroSky offers 25% discount with coupon code XMAS, Mini Linux VPS monthly recurring price down to $5.24/mo, hosted in France or Canada.
CPU: 1 vCPU AMD EPYC
Memory: 2 GB ECC RAM
Storage: 20 GB NVMe SSD (Ceph backed)
Network: 2 Gbps port, unmetered bandwidth, fair use policy
Virtualization: KVM, full root access
IPv4: 1 dedicated IPv4 included
Location: France / Canada
PayPal and crypto accepted.`}
	info := fallbackInfo(post, detail)
	if info.Merchant != "PetroSky" {
		t.Errorf("商家应为 PetroSky，得到 %s", info.Merchant)
	}
	for _, want := range []string{"France / Canada", "1 vCore", "2GB RAM", "20GB NVMe", "2 Gbps", "不限流量", "KVM", "IPv4"} {
		if !strings.Contains(info.Plan, want) {
			t.Errorf("套餐行应含 %s，得到 %s", want, info.Plan)
		}
	}
	if !strings.HasPrefix(info.Price, "$5.24/mo") || !strings.Contains(info.Price, "25% OFF") {
		t.Errorf("价格提取错误: %s", info.Price)
	}
	if info.Coupon != "XMAS" {
		t.Errorf("优惠码应为 XMAS，得到 %s", info.Coupon)
	}
}

func TestExtractMerchantVariants(t *testing.T) {
	cases := []struct{ title, author, want string }{
		{"Godlike Host - KVM VPS from $2/mo", "godlike", "Godlike Host"},
		{"RackNerd Black Friday Deals", "dustinc", "RackNerd"},
		{"Black Friday Mega Sale | VPS $7/yr", "SomeHost", "SomeHost"},
		{"[Summer Sale] Cheap VPS 9.99€/yr", "oidisk", "oidisk"},
		{"MAM-JAHN | Frankfurt DE | EPYC KVM", "mamjahn", "MAM-JAHN"},
		{"", "OnlyAuthor", "OnlyAuthor"},
	}
	for _, c := range cases {
		if got := extractMerchant(c.title, c.author); got != c.want {
			t.Errorf("extractMerchant(%q,%q)=%q 期望 %q", c.title, c.author, got, c.want)
		}
	}
	// 地点：城市覆盖国家、多地点并列
	if got := extractLocation("Special offer in Frankfurt, Germany!"); got != "Frankfurt" {
		t.Errorf("Frankfurt, Germany 应只显示 Frankfurt，得到 %s", got)
	}
	if got := extractLocation("Available in London, Paris and Tokyo"); got != "London / Paris / Tokyo" {
		t.Errorf("多地点并列错误: %s", got)
	}
}

// Lang 2026-12-30 真实推送回归（discussion/225742 腾讯云）：
// 优惠码误抓 field、价格误取标准月付 $4.20、CPU 缺失（2 vCPUs 复数）
func TestFallbackInfoTencentSample(t *testing.T) {
	post := Post{
		Title:  "[SG/JP] Tencent Cloud VPS | New users: 2GB $10.08, 4GB $28.80 first year | $35 off $70+",
		Author: "intldevcloudsupport",
		URL:    "https://lowendtalk.com/discussion/225742/x",
	}
	detail := &Detail{Text: `First time buying Lighthouse? In Singapore and Tokyo, 2GB is $10.08 and 4GB is $28.80 for the first year. No code needed.
Already have a box with us? You can use XMS27NY70FORUM for $35 off a new eligible annual order of $70+.
Both come with 2 vCPUs (KVM) and a dedicated public IP.
- 2GB RAM — 40GB SSD, 512GB outbound/month. First year $10.08 for new users. Current standard rate $4.20/month ($50.40 for 12 months). Peak 20 Mbps.
- 4GB RAM — 60GB SSD, 1,536GB outbound/month. First year $28.80 for new users. Current standard rate $6/month.
Open the holiday page and enter XMS27NY70FORUM in the Voucher Code field.`}
	info := fallbackInfo(post, detail)
	if info.Coupon != "XMS27NY70FORUM" {
		t.Errorf("优惠码应为 XMS27NY70FORUM，得到 %s", info.Coupon)
	}
	// 2GB/4GB 两款配置：多套餐拆分，各自首年价
	if len(info.Plans) != 2 || info.Plans[0].Price != "$10.08（首年）" ||
		info.Plans[1].Price != "$28.80（首年）" {
		t.Errorf("应拆 2 款各自首年价，得到 %+v", info.Plans)
	}
	if info.CPU != "2 vCore" {
		t.Errorf("CPU 应为 2 vCore，得到 %q", info.CPU)
	}
	if info.Merchant != "Tencent Cloud" || info.Location != "新加坡 / 东京" {
		t.Errorf("商家/地点错误: %s / %s", info.Merchant, info.Location)
	}
	if extractCoupon("enter the code in the Voucher Code field, no code needed") != "" {
		t.Error("普通词 field/needed 不应认作优惠码")
	}
}
