package bot

import (
	"strings"
	"testing"
)

func TestNeutralize(t *testing.T) {
	cases := []struct {
		input    string
		contains string
		notEqual string
	}{
		{"visit example.com now", "example" + zwsp + ".com", "example.com"},
		{"mail sales@example.com please", "@" + zwsp, "sales@example.com"},
		{"ip 192.168.1.1 assigned", "192." + zwsp, "192.168.1.1"},
		{"includes /64 IPv6", "/" + zwsp + "64", "/64"},
		{"price $12.99/year", "$12.99", ""},
	}
	for _, c := range cases {
		got := Neutralize(c.input)
		if !strings.Contains(got, c.contains) {
			t.Errorf("Neutralize(%q) = %q，应包含 %q", c.input, got, c.contains)
		}
		if c.notEqual != "" && strings.Contains(got, c.notEqual) {
			t.Errorf("Neutralize(%q) = %q，不应原样包含 %q", c.input, got, c.notEqual)
		}
	}
}

func TestFormatMessageEscapeAndHiddenLinks(t *testing.T) {
	post := Post{
		ID:    "900001",
		Title: "Host <b>Sale</b> & Deals at example.com",
		URL:   "https://lowendtalk.com/discussion/900001/x",
	}
	info := &OfferInfo{
		Merchant: "ExampleHost",
		Plan:     "2GB KVM, /64 IPv6, ip 10.0.0.1",
		Price:    "$12/年",
		Coupon:   "LET<2026>",
		OrderURL: "https://examplehost.test/cart.php?a=add&pid=12",
		Risk:     "续费可能涨价",
		Summary:  "法兰克福机房，联系 sales@example.com",
	}
	msg := FormatMessage(post, info)

	// HTML 转义
	if strings.Contains(msg, "<b>Sale</b> &") || !strings.Contains(msg, "&lt;b&gt;") || !strings.Contains(msg, "&amp;") {
		t.Errorf("标题未正确转义: %s", msg)
	}
	if !strings.Contains(msg, "LET&lt;2026&gt;") {
		t.Errorf("优惠码未转义: %s", msg)
	}
	// 隐藏链接：购买链接与帖子链接，href 中 & 转义为 &amp;
	if !strings.Contains(msg, `<a href="https://examplehost.test/cart.php?a=add&amp;pid=12">购买链接</a>`) {
		t.Errorf("购买隐藏链接错误: %s", msg)
	}
	if !strings.Contains(msg, `<a href="https://lowendtalk.com/discussion/900001/x">帖子链接</a>`) {
		t.Errorf("帖子隐藏链接错误: %s", msg)
	}
	// 正文防自动跳转
	if strings.Contains(msg, "example.com") && !strings.Contains(msg, "example"+zwsp+".com") {
		t.Errorf("域名未防跳转: %s", msg)
	}
	if !strings.Contains(msg, "/"+zwsp+"64") {
		t.Errorf("/64 未防跳转: %s", msg)
	}
	// 精简：摘要/风险不推送
	if strings.Contains(msg, "法兰克福机房") || strings.Contains(msg, "风险提示") || strings.Contains(msg, "附加") {
		t.Errorf("推送不应带摘要/风险/附加: %s", msg)
	}
	// 字段齐全
	for _, want := range []string{"🔥 <b>", "商家：ExampleHost", "套餐配置：", "价格：$12/年", "优惠码：<code>"} {
		if !strings.Contains(msg, want) {
			t.Errorf("消息缺少 %q: %s", want, msg)
		}
	}
}

func TestFormatMessageNoOrderURL(t *testing.T) {
	post := Post{Title: "T", URL: "https://lowendtalk.com/discussion/1/x"}
	msg := FormatMessage(post, &OfferInfo{Summary: "摘要", OrderURL: "javascript:alert(1)"})
	if strings.Contains(msg, "购买链接") || strings.Contains(msg, "javascript:") {
		t.Errorf("非法购买链接不应出现: %s", msg)
	}
	if !strings.Contains(msg, "帖子链接") {
		t.Errorf("应保留帖子链接: %s", msg)
	}
	if strings.Contains(msg, "摘要") {
		t.Errorf("推送不应带正文摘要: %s", msg)
	}
}
