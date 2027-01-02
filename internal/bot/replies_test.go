package bot

import (
	"context"
	"strings"
	"testing"
	"time"
)

const replyDetailHTML = `<html><body>
<div id="Discussion_123" class="ItemDiscussion">
<a class="Username">GreenCloud</a>
<div class="Message userContent">Black Friday megathread, deals in replies.</div>
</div>
<ul>
<li id="Comment_1001"><a class="Username">someuser</a>
<time datetime="2026-12-30T10:00:00Z"></time>
<div class="Message userContent">Thanks! Great deals</div></li>
<li id="Comment_1002"><a class="Username">GreenCloud</a>
<time datetime="2026-12-30T11:00:00Z"></time>
<div class="Message userContent">Flash drop: 2 vCPU Ryzen 9950X, 4 GB RAM, 60 GB NVMe, 1 Gbps, $24/year recurring, code GCFLASH. Order: https://host.test/cart</div></li>
<li id="Comment_1003"><a class="Username">GreenCloud</a>
<time datetime="2026-12-30T11:05:00Z"></time>
<div class="Message userContent">Restocking soon, stay tuned!</div></li>
</ul>
<div class="Pager"><a href="/discussion/123/greencloud/p3">3</a></div>
</body></html>`

func TestParseReplies(t *testing.T) {
	detail, err := ParseDetailAt([]byte(replyDetailHTML),
		"https://lowendtalk.com/discussion/123/greencloud", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if detail.MaxPage != 3 {
		t.Errorf("MaxPage=%d 期望 3", detail.MaxPage)
	}
	if len(detail.Replies) != 3 {
		t.Fatalf("回复数=%d 期望 3", len(detail.Replies))
	}
	r := detail.Replies[1]
	if r.ID != "1002" || r.Author != "GreenCloud" || !strings.Contains(r.Text, "Flash drop") {
		t.Errorf("楼主配置回复解析错误: %+v", r)
	}
	if !hasOfferKeywords(r.Text) {
		t.Error("楼主配置回复应含关键词")
	}
	if hasOfferKeywords(detail.Replies[2].Text) {
		t.Error("楼主闲聊回复不应含关键词")
	}
}

func TestReplyBaselineAndDedupe(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	state := LoadState()
	state.MarkPushedMeta("123", "t", "https://lowendtalk.com/discussion/123/x", "", "h", time.Time{})
	state.UpdateReplyBaseline("123", "1001", "GreenCloud")
	record, _ := state.PushedRecordOf("123")
	if record.LastComment != "1001" || record.Author != "GreenCloud" {
		t.Fatalf("基线错误: %+v", record)
	}
	hash := ContentHash("123", "1002", "text")
	if state.IsReplyPushed(hash) {
		t.Fatal("未补推不应命中去重")
	}
	state.MarkReplyPushed(hash, "123", "活动更新：t", "u", "s")
	state = LoadState()
	if !state.IsReplyPushed(hash) {
		t.Fatal("重载后补推去重应保留")
	}
}

// 楼主回复提取必须用回复新值，不能被标题里的首楼旧价格/旧配置盖掉。
func TestReplyExtractionUsesReplyNotTitle(t *testing.T) {
	post := Post{ID: "223853", Author: "ServerHost",
		Title: "ServerHost Black Friday | $7/yr Linux VPS | 1 GB RAM | code OLDCODE7",
		URL:   "https://lowendtalk.com/discussion/223853/x"}
	reply := &Detail{FromReply: true, Author: "ServerHost",
		Text:       "New flash drop: 4 GB RAM, 60 GB NVMe, $24/year recurring, code GCFLASH24. Order: https://host.test/cart",
		OrderLinks: []Link{{URL: "https://host.test/cart", Text: "Order"}}}
	info := fallbackInfo(post, reply)
	if !strings.Contains(info.Price, "24") || strings.Contains(info.Price, "$7") {
		t.Errorf("价格应取回复新值 $24，得到 %q", info.Price)
	}
	if info.Coupon != "GCFLASH24" {
		t.Errorf("优惠码应取回复新码，得到 %q", info.Coupon)
	}
	if !strings.Contains(info.RAM, "4") {
		t.Errorf("内存应取回复 4 GB，得到 %q", info.RAM)
	}
	if info.OrderURL != "https://host.test/cart" {
		t.Errorf("购买链接应取回复链接，得到 %q", info.OrderURL)
	}
	// NodeAtlas payload 同样只从回复补齐
	payload := buildNodeAtlasPayload(post, &OfferInfo{}, reply)
	if payload.Price != "24" || payload.Coupon != "GCFLASH24" {
		t.Errorf("payload 应取回复新值，得到 price=%q coupon=%q", payload.Price, payload.Coupon)
	}
	// 首楼提取不受影响：标题价格仍可命中
	first := fallbackInfo(post, &Detail{Text: "Linux VPS special, order now"})
	if !strings.Contains(first.Price, "7") {
		t.Errorf("首楼价格应仍能取标题 $7，得到 %q", first.Price)
	}
}

// 回复里没有新配置/价格/优惠码时，不拿标题旧内容凑数。
func TestReplyWithoutOfferExtractsNothing(t *testing.T) {
	post := Post{ID: "223853", Author: "ServerHost",
		Title: "ServerHost Black Friday | $7/yr Linux VPS | 1 GB RAM",
		URL:   "https://lowendtalk.com/discussion/223853/x"}
	reply := &Detail{FromReply: true, Author: "ServerHost",
		Text: "Thanks everyone, restocking soon, stay tuned!"}
	info := fallbackInfo(post, reply)
	if info.Price != "" || info.Coupon != "" || info.RAM != "" {
		t.Errorf("回复无优惠不应提取到旧值: %+v", info)
	}
	if hasExtractedOffer(info) {
		t.Error("回复无优惠不应判定为可推送")
	}
	payload := buildNodeAtlasPayload(post, &OfferInfo{}, reply)
	if payload.Price != "" || payload.Coupon != "" {
		t.Errorf("payload 不应补标题旧值: price=%q coupon=%q", payload.Price, payload.Coupon)
	}
}

// AI 结果若用了标题旧价格/旧码/旧链接，校验清除；回复新值保留。
func TestSanitizeReplyInfo(t *testing.T) {
	reply := &Detail{FromReply: true,
		Text:       "Flash: $24/year, code GCFLASH24",
		OrderLinks: []Link{{URL: "https://host.test/new"}}}
	info := &OfferInfo{Price: "$7/yr", Coupon: "OLDCODE7",
		OrderURL: "https://host.test/old"}
	sanitizeReplyInfo(info, reply)
	if info.Price != "" || info.Coupon != "" || info.OrderURL != "" {
		t.Errorf("标题旧值应被清除: %+v", info)
	}
	info = &OfferInfo{Price: "$24/year", Coupon: "GCFLASH24",
		OrderURL: "https://host.test/new"}
	sanitizeReplyInfo(info, reply)
	if info.Price == "" || info.Coupon == "" || info.OrderURL == "" {
		t.Errorf("回复新值应保留: %+v", info)
	}
}

// checkReplies 集成：楼主新回复含新价格补推 1 条；同一回复去重后不重复；
// 楼主闲聊回复不推。
func TestCheckRepliesPushesReplyContentOnce(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	state := LoadState()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	post := Post{ID: "123", Author: "GreenCloud",
		Title: "GreenCloud Black Friday | $7/yr | 1 GB RAM",
		URL:   "https://lowendtalk.com/discussion/123/x"}
	state.MarkPushedMeta("123", post.Title, post.URL, "", "h", time.Time{})
	state.UpdateReplyBaseline("123", "1001", "GreenCloud")
	cfg := defaultConfig()
	cfg.ExtractMode = "none"
	cfg.PostLookbackDays = 7
	detail := &Detail{Author: "GreenCloud", Replies: []Reply{
		{ID: "1002", Author: "GreenCloud", PostedAt: now.Add(-time.Hour),
			Text: "Flash drop: 4 GB RAM, $24/year, code GCFLASH24"},
		{ID: "1003", Author: "GreenCloud", PostedAt: now.Add(-time.Minute),
			Text: "Restocking soon, stay tuned!"},
	}}
	n, err := checkReplies(context.Background(), cfg, state, nil,
		post, detail, ScanOptions{DryRun: true}, now)
	if err != nil || n != 1 {
		t.Fatalf("应补推 1 条，得到 n=%d err=%v", n, err)
	}
	// 同一回复已补推过：去重命中，不再推
	hash := ContentHash("123", "1002", detail.Replies[0].Text)
	state.MarkReplyPushed(hash, "123", "活动更新", post.URL, "")
	n, err = checkReplies(context.Background(), cfg, state, nil,
		post, detail, ScanOptions{DryRun: true}, now)
	if err != nil || n != 0 {
		t.Fatalf("同一回复不应重复补推，得到 n=%d err=%v", n, err)
	}
}

// 回复含按钮链接 + 黑五促销 + 配置：链接 href、活动、配置、价格全提取。
func TestReplyButtonLinkAndBlackFriday(t *testing.T) {
	html := `<html><body>
<div id="Discussion_456" class="ItemDiscussion">
<a class="Username">HostCo</a>
<div class="Message userContent">Regular plans inside.</div>
</div>
<ul>
<li id="Comment_2001"><div class="Comment">
<a class="Username" href="https://lowendtalk.com/profile/HostCo">HostCo</a>
<time datetime="2027-01-02T10:00:00Z"></time>
<div class="Message userContent">Black Friday flash sale is live!
2 vCPU, 4 GB RAM, 60 GB NVMe, $24/year, code BF2027
<button class="OrderBtn"><a href="https://host.test/cart.php?a=add&amp;pid=99">Order Now</a></button>
<a class="Button Primary" href="https://host.test/black-friday">Black Friday Deals</a>
</div>
<div class="Signature"><a href="https://host.test/signature-old">old signature link</a></div>
</div></li>
</ul>
</body></html>`
	detail, err := ParseDetailAt([]byte(html),
		"https://lowendtalk.com/discussion/456/hostco", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Replies) != 1 {
		t.Fatalf("回复数=%d 期望 1", len(detail.Replies))
	}
	r := detail.Replies[0]
	foundBtn := false
	for _, l := range r.OrderLinks {
		if strings.Contains(l.URL, "cart.php") {
			foundBtn = true
		}
		if strings.Contains(l.URL, "signature-old") || strings.Contains(l.URL, "lowendtalk.com") {
			t.Errorf("不应抓签名/站内链接: %s", l.URL)
		}
	}
	if !foundBtn {
		t.Fatalf("按钮订购链接未抓到: %+v", r.OrderLinks)
	}
	post := Post{ID: "456", Author: "HostCo", Title: "HostCo VPS deals",
		URL: "https://lowendtalk.com/discussion/456/hostco"}
	info := fallbackInfo(post, &Detail{FromReply: true, Text: r.Text,
		Links: r.Links, OrderLinks: r.OrderLinks, Author: r.Author})
	if !strings.Contains(info.Promo, "黑色星期五") {
		t.Errorf("应提取黑五活动，得到 %q", info.Promo)
	}
	if !strings.Contains(info.Price, "24") || info.Coupon != "BF2027" ||
		!strings.Contains(info.RAM, "4") {
		t.Errorf("配置/价格/优惠码提取错误: %+v", info)
	}
	if !strings.Contains(info.OrderURL, "cart.php") {
		t.Errorf("购买链接应为按钮链接，得到 %q", info.OrderURL)
	}
	msg := FormatMessage(post, info)
	if !strings.Contains(msg, "活动：黑色星期五") {
		t.Errorf("推送应含活动行:\n%s", msg)
	}
}

// 活动更新推送必须带回复直达链接：套餐在后面页回复里时，
// 首楼链接点开看不到套餐（natvps 225132 实证）。
func TestReplyDirectURL(t *testing.T) {
	detail, err := ParseDetailAt([]byte(replyDetailHTML),
		"https://lowendtalk.com/discussion/123/greencloud/p2", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r := detail.Replies[1]
	want := "https://lowendtalk.com/discussion/comment/1002/#Comment_1002"
	if r.URL != want {
		t.Errorf("回复直达链接=%q 期望 %q", r.URL, want)
	}
	post := Post{ID: "123", Title: "t", URL: r.URL}
	msg := FormatMessage(post, &OfferInfo{Merchant: "GreenCloud", Price: "$24/year"})
	if !strings.Contains(msg, want) {
		t.Errorf("推送应含回复直达链接:\n%s", msg)
	}
}

// AI 编造套餐（价格/配置在来源文本找不到）整款丢弃；真实套餐保留。
func TestAIHallucinatedPlanDropped(t *testing.T) {
	text := "KVM-NAT-4G: 2 vCPU / 4 GB RAM / 30 GB SSD / 2 TB - $12.99/mo\n" +
		"KVM-NAT-8G: 4 vCPU / 8 GB RAM / 60 GB SSD / 3 TB - $18.99/mo"
	detail := &Detail{FromReply: true, Text: text}
	info := &OfferInfo{IsOffer: true, Merchant: "hopbits", Plans: []*OfferInfo{
		{CPU: "2 vCore", RAM: "4 GB", Disk: "30 GB SSD", Price: "$12.99/mo"},
		{CPU: "4 vCore", RAM: "8 GB", Disk: "60 GB SSD", Price: "$18.99/mo"},
		{CPU: "16 vCore", RAM: "64 GB", Disk: "500 GB SSD", Price: "$99.99/mo"},
	}}
	normalizeAIPlans(info, Post{ID: "225132", Title: "natvps"}, detail)
	if len(info.Plans) != 2 {
		t.Fatalf("编造款应丢弃，剩 %d 款: %+v", len(info.Plans), info.Plans)
	}
	for _, p := range info.Plans {
		if strings.Contains(p.Price, "99.99") {
			t.Errorf("编造价格不应保留: %+v", p)
		}
	}
	if !priceInText("$5.50/year plans", "$5.5/年") || priceInText("$112/year", "$12/年") {
		t.Error("价格数值匹配应容忍写法差异且不认子串")
	}
}
