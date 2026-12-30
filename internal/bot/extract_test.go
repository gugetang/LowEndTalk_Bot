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
	if info.Price != "$2/mo" {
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
	for _, want := range []string{"商家：ExampleHost", "套餐：2 vCore / 2GB RAM / 40GB NVMe", "价格：$12/year", "优惠码：LET2026", ">订购</a>", ">讨论原文</a>"} {
		if !strings.Contains(msg, want) {
			t.Errorf("推送格式应含 %s，得到:\n%s", want, msg)
		}
	}
}
