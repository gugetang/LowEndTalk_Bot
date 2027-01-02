package bot

import (
	"strings"
	"testing"
	"time"
)

// Servitro 帖（discussion/225852）首帖真实结构：3 个配置各带独立
// 购买链接，价格/优惠码写在链接后。以前只推第一款且优惠码串到第一款。
const servitroText = `Hello LET users,

Happy New Year 2027! To celebrate, we're giving away $100, split among 10 lucky winners ($10 each).

Frankfurt Virtual Server

EPYC $1 Server

1 vCore

1 GB DDR4 RAM

10 GB NVMe

1Gbps Port

1 TB Traffic

1x IPv4

1x IPv6 /64
https://my.servitro.com/store/virtual-servers/usd1-server

$12/year

Virtual-1 AMD EPYC 7713

1 vCore

4 GB DDR4 RAM

25 GB NVMe

10Gbps Port

1 TB Traffic

1x IPv4

1x IPv6 /64
https://my.servitro.com/store/virtual-servers/virtual-1

Use the coupon code S8KQX51KF6 to get it for $20/year.

Virtual-1 Ryzen 9 9950X

1 vCore

4 GB DDR5 RAM

25 GB NVMe

10Gbps Port

1 TB Traffic

1x IPv4

1x IPv6 /64
https://my.servitro.com/store/virtual-servers-ryzen-9-9950x-frankfurt/virtual-1

Use the coupon code BFJH1873LA to get it for $35.20/year.

After ordering, open a ticket mentioning this ad and we will double your CPU, disk and traffic!

Looking Glass: https://servitro.com/frankfurt

Status page: https://status.servitro.com/`

func servitroDetail() *Detail {
	links := []Link{
		{URL: "https://my.servitro.com/store/virtual-servers/usd1-server", Text: "https://my.servitro.com/store/virtual-servers/usd1-server"},
		{URL: "https://my.servitro.com/store/virtual-servers/virtual-1", Text: "https://my.servitro.com/store/virtual-servers/virtual-1"},
		{URL: "https://my.servitro.com/store/virtual-servers-ryzen-9-9950x-frankfurt/virtual-1", Text: "https://my.servitro.com/store/virtual-servers-ryzen-9-9950x-frankfurt/virtual-1"},
		{URL: "https://servitro.com/frankfurt", Text: "https://servitro.com/frankfurt"},
		{URL: "https://status.servitro.com/", Text: "https://status.servitro.com/"},
	}
	return &Detail{Text: servitroText, Author: "Servitro", OrderLinks: links}
}

func TestMultiPlanServitro(t *testing.T) {
	post := Post{ID: "225852", Title: "Servitro - Happy New Year 2027! $100 Giveaway + EPYC/Ryzen KVM VPS from $12/year in Frankfurt",
		Author: "Servitro", URL: "https://lowendtalk.com/discussion/225852/x"}
	info := fallbackInfo(post, servitroDetail())
	if len(info.Plans) != 3 {
		t.Fatalf("应提取 3 个套餐，得到 %d: %+v", len(info.Plans), info.Plans)
	}
	want := []struct{ name, ram, disk, price, coupon, url string }{
		{"EPYC $1 Server", "1 GB", "10 GB NVMe", "$12/year", "", "usd1-server"},
		{"Virtual-1 AMD EPYC 7713", "4 GB", "25 GB NVMe", "$20/year", "S8KQX51KF6", "virtual-servers/virtual-1"},
		{"Virtual-1 Ryzen 9 9950X", "4 GB", "25 GB NVMe", "$35.20/year", "BFJH1873LA", "ryzen-9-9950x"},
	}
	for i, w := range want {
		p := info.Plans[i]
		if p.Name != w.name || p.RAM != w.ram || p.Disk != w.disk ||
			p.Price != w.price || p.Coupon != w.coupon || !strings.Contains(p.OrderURL, w.url) {
			t.Errorf("套餐%d 不对: %+v", i+1, p)
		}
		if p.Location != "法兰克福" || p.Virt != "KVM" {
			t.Errorf("套餐%d 共享字段不对: location=%s virt=%s", i+1, p.Location, p.Virt)
		}
	}
	if !strings.Contains(info.Plans[1].CPU, "EPYC 7713") ||
		!strings.Contains(info.Plans[2].CPU, "Ryzen 9 9950X") {
		t.Errorf("CPU 型号串款: %s / %s", info.Plans[1].CPU, info.Plans[2].CPU)
	}
	// 顶层同步第一款，优惠码不串款
	if info.Price != "$12/year" || info.Coupon != "" {
		t.Errorf("顶层应为第一款且无优惠码: price=%s coupon=%s", info.Price, info.Coupon)
	}
	msg := FormatMessage(post, info)
	for _, s := range []string{"【套餐1】", "【套餐2】", "【套餐3】", "$12/year", "$20/year",
		"$35.20/year", "S8KQX51KF6", "BFJH1873LA", "usd1-server", "ryzen-9-9950x", "帖子链接"} {
		if !strings.Contains(msg, s) {
			t.Errorf("TG 消息缺 %q:\n%s", s, msg)
		}
	}
	payloads := buildNodeAtlasPayloads(post, info, servitroDetail(), time.Time{})
	if len(payloads) != 3 {
		t.Fatalf("NodeAtlas 应 3 条，得到 %d", len(payloads))
	}
	wantIDs := []string{"225852", "225852-2", "225852-3"}
	wantPrices := []string{"12", "20", "35.2"}
	for i, pl := range payloads {
		if pl.SourceID != wantIDs[i] || pl.Price != wantPrices[i] || pl.PricePeriod != "year" {
			t.Errorf("payload%d 不对: %+v", i, pl)
		}
	}
	if payloads[0].Coupon != "" || payloads[1].Coupon != "S8KQX51KF6" ||
		payloads[2].Coupon != "BFJH1873LA" {
		t.Errorf("payload 优惠码串款: %+v", payloads)
	}
	if !strings.Contains(payloads[2].BuyURL, "ryzen") || payloads[2].ProductName != "Virtual-1 Ryzen 9 9950X" {
		t.Errorf("payload3 链接/产品名不对: %+v", payloads[2])
	}
}

func TestSinglePlanUnchanged(t *testing.T) {
	post := Post{ID: "1", Title: "ExampleHost KVM VPS $12/year", Author: "ExampleHost",
		URL: "https://lowendtalk.com/discussion/1/x"}
	detail := &Detail{Text: "1 vCore\n2 GB RAM\n20 GB NVMe\n1 Gbps\n$12/year or $2/month\nOrder: https://example.com/cart.php?a=add&pid=1",
		Author:     "ExampleHost",
		OrderLinks: []Link{{URL: "https://example.com/cart.php?a=add&pid=1", Text: "Order"}}}
	info := fallbackInfo(post, detail)
	if len(info.Plans) != 0 {
		t.Fatalf("单套餐不应拆分: %+v", info.Plans)
	}
	if info.Price == "" || info.RAM != "2 GB" {
		t.Errorf("单套餐提取不对: %+v", info)
	}
	if payloads := buildNodeAtlasPayloads(post, info, detail, time.Time{}); len(payloads) != 1 ||
		payloads[0].SourceID != "1" {
		t.Errorf("单套餐 payload 不对: %+v", payloads)
	}
}

func TestMultiPlanReply(t *testing.T) {
	post := Post{ID: "9", Title: "Host Black Friday $99/year old", Author: "Host",
		URL: "https://lowendtalk.com/discussion/9/x"}
	reply := &Detail{FromReply: true, Author: "Host",
		Text: "Black Friday restock:\n\nPlan A\n2 vCore\n4 GB RAM\n40 GB NVMe\nOrder Now (https://host.example.com/cart.php?a=add&pid=1)\n$24/year\n\nPlan B\n4 vCore\n8 GB RAM\n80 GB NVMe\nOrder Now (https://host.example.com/cart.php?a=add&pid=2)\nUse coupon code BF50OFF for $48/year.",
		OrderLinks: []Link{
			{URL: "https://host.example.com/cart.php?a=add&pid=1", Text: "Order Now"},
			{URL: "https://host.example.com/cart.php?a=add&pid=2", Text: "Order Now"},
		}}
	info := fallbackInfo(post, reply)
	if len(info.Plans) != 2 {
		t.Fatalf("回复应提取 2 个套餐，得到 %d", len(info.Plans))
	}
	if info.Plans[0].Price != "$24/year" || info.Plans[0].Coupon != "" ||
		info.Plans[1].Price != "$48/year" || info.Plans[1].Coupon != "BF50OFF" {
		t.Errorf("回复套餐价格/优惠码不对: %+v / %+v", info.Plans[0], info.Plans[1])
	}
	for _, plan := range info.Plans {
		if strings.Contains(plan.Price, "99") {
			t.Errorf("标题旧价格不应进入套餐: %+v", plan)
		}
	}
}

func TestMultiPlanPriceAnchorsSharedLink(t *testing.T) {
	post := Post{ID: "2", Title: "Host VPS deals", Author: "Host",
		URL: "https://lowendtalk.com/discussion/2/x"}
	detail := &Detail{Author: "Host",
		Text:       "Small\n1 vCore\n1 GB RAM\n10 GB SSD\n$10/year\n\nLarge\n4 vCore\n8 GB RAM\n100 GB SSD\n$60/year\n\nOrder here: https://host.example.com/order",
		OrderLinks: []Link{{URL: "https://host.example.com/order", Text: "Order"}}}
	info := fallbackInfo(post, detail)
	if len(info.Plans) != 2 {
		t.Fatalf("价格锚点应提取 2 个套餐，得到 %d", len(info.Plans))
	}
	if info.Plans[0].Price != "$10/year" || info.Plans[1].Price != "$60/year" ||
		info.Plans[1].RAM != "8 GB" {
		t.Errorf("价格锚点套餐不对: %+v / %+v", info.Plans[0], info.Plans[1])
	}
}

func TestAIPlansNormalize(t *testing.T) {
	post := Post{ID: "225852", Title: "Servitro deals", Author: "Servitro"}
	info, ok := ParseAIJSON(`{"is_offer":true,"merchant":"Servitro","plans":[
		{"name":"EPYC $1 Server","cpu":"1 vCore EPYC","ram":"1 GB","disk":"10 GB NVMe","price":"$12/year","coupon":"","order_url":"https://my.servitro.com/store/virtual-servers/usd1-server"},
		{"name":"Virtual-1","cpu":"1 vCore","ram":"4 GB","disk":"25 GB NVMe","price":"$20/year","coupon":"S8KQX51KF6","order_url":"https://my.servitro.com/store/virtual-servers/virtual-1"},
		{"name":"编造款","cpu":"99 vCore","price":"$1/year","coupon":"FAKECODE1","order_url":"https://evil.example.com/cart"}
	]}`)
	if !ok {
		t.Fatal("AI JSON 解析失败")
	}
	normalizeAIPlans(info, post, servitroDetail())
	if len(info.Plans) != 3 {
		t.Fatalf("AI 应保留 3 款，得到 %d", len(info.Plans))
	}
	// 编造款的优惠码/链接在正文找不到，必须清除
	if info.Plans[2].Coupon != "" || info.Plans[2].OrderURL != "" {
		t.Errorf("编造字段未清除: %+v", info.Plans[2])
	}
	if info.Price != "$12/year" || info.Merchant != "Servitro" {
		t.Errorf("顶层同步不对: %+v", info)
	}
}

// Linveo 帖（discussion/225840）真实结构：3 个配置共用订购链接组，
// 价格/优惠码在每款末行，内存写 MB 且带千分位。
func TestMultiPlanLinveo(t *testing.T) {
	post := Post{ID: "225840", Title: "Linveo.com - Intel KVM VPS with 4GB RAM and NVMe disk from $2.81/month - Ohio and Texas",
		Author: "lnx", URL: "https://lowendtalk.com/discussion/225840/x"}
	detail := &Detail{Author: "lnx",
		Text: `Happy New Year and welcome to the Linveo 2027 Intel sales thread! All nodes feature Intel Xeon Gold 6140 processors. Both locations feature 10 Gigabit connections and NVMe SSDs.

Coupon code LET27INTELKVM2027

Package Groups
Intel KVM VPS (https://billing.linveo.com/order/main/index/intel-kvm-vps)
Windows KVM VPS (https://billing.linveo.com/order/main/packages/windows-kvm-vps)

Intel KVM 4GB

4096 MB RAM

2 CPU Cores

25 GB NVMe SSD

2000 GB Bandwidth

Price: $2.81/month with coupon code LET27INTELKVM2027

Intel KVM 8GB

8192 MB RAM

4 CPU Cores

50 GB NVMe SSD

2000 GB Bandwidth

Price: $4.02/month with coupon code LET27INTELKVM2027

Intel KVM 16GB

16,384 MB RAM

6 CPU Cores

100 GB NVMe SSD

4000 GB Bandwidth

Price: $8.03/month with coupon code LET27INTELKVM2027

Intel KVM VPS Features

- Intel Xeon Gold 6140 CPUs
- 1 IPv4 IP
- /64 IPv6 Subnet`,
		OrderLinks: []Link{
			{URL: "https://billing.linveo.com/order/main/index/intel-kvm-vps", Text: "Intel KVM VPS"},
			{URL: "https://billing.linveo.com/order/main/packages/windows-kvm-vps", Text: "Windows KVM VPS"},
		}}
	info := fallbackInfo(post, detail)
	if len(info.Plans) != 3 {
		t.Fatalf("应提取 3 个套餐，得到 %d", len(info.Plans))
	}
	want := []struct{ name, cpu, ram, disk, price string }{
		{"Intel KVM 4GB", "2 vCore Xeon Gold 6140", "4 GB", "25 GB NVMe", "$2.81/month"},
		{"Intel KVM 8GB", "4 vCore Xeon Gold 6140", "8 GB", "50 GB NVMe", "$4.02/month"},
		{"Intel KVM 16GB", "6 vCore Xeon Gold 6140", "16 GB", "100 GB NVMe", "$8.03/month"},
	}
	for i, w := range want {
		p := info.Plans[i]
		if p.Name != w.name || p.CPU != w.cpu || p.RAM != w.ram || p.Disk != w.disk ||
			p.Price != w.price || p.Coupon != "LET27INTELKVM2027" ||
			p.OrderURL != "https://billing.linveo.com/order/main/index/intel-kvm-vps" {
			t.Errorf("套餐%d 不对: %+v", i+1, p)
		}
	}
	msg := FormatMessage(post, info)
	for _, s := range []string{"【套餐1】", "【套餐3】", "$2.81/month", "$4.02/month", "$8.03/month"} {
		if !strings.Contains(msg, s) {
			t.Errorf("TG 消息缺 %q", s)
		}
	}
	payloads := buildNodeAtlasPayloads(post, info, detail, time.Time{})
	if len(payloads) != 3 || payloads[1].SourceID != "225840-2" ||
		payloads[2].Price != "8.03" || payloads[2].PricePeriod != "month" ||
		payloads[2].Memory != "16 GB" {
		t.Errorf("NodeAtlas payload 不对: %+v", payloads)
	}
}
