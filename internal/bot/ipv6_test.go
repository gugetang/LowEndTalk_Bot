package bot

import (
	"strings"
	"testing"
	"time"
)

func TestExtractIPv6Variants(t *testing.T) {
	cases := []struct{ in, want string }{
		{"1x IPv6 /64", "/64"},
		{"/64 IPv6 Subnet", "/64"},
		{"IPv6 /48 subnet included", "/48"},
		{"1x /56", "/56"},
		{"1 IPv4 + 1 IPv6 IP address", "1个"},
		{"IPv4 & IPv6 included", "有"},
		{"IPv4 and IPv6", "有"},
		{"Native IPv6 support", "有"},
		{"Dual stack networking", "有"},
		{"dual-stack", "有"},
		{"IPv6 address included", "有"},
		{"2x IPv6", "2个"},
		{"IPv6: 1", "1个"},
		{"No IPv6", ""},
		{"IPv6 not available", ""},
		{"IPv6 is not included", ""},
		{"IPv6 coming soon", ""},
		{"IPv4 only, no IPv6", ""},
		{"without IPv6", ""},
		{"1x IPv4\n2GB RAM", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := extractIPv6(c.in); got != c.want {
			t.Errorf("extractIPv6(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestExtractIPv4Variants(t *testing.T) {
	cases := []struct{ in, want string }{
		{"1x IPv4", "1个"},
		{"2 IPv4 addresses", "2个"},
		{"IPv4: 1", "1个"},
		{"Dedicated IPv4 included", "1个"},
		{"IPv4 & IPv6", "1个"},
		{"IPv6 only", ""},
		{"No IPv4, IPv6 /64 only", ""},
		{"1x IPv6 /64", ""},
	}
	for _, c := range cases {
		if got := extractIPv4(c.in); got != c.want {
			t.Errorf("extractIPv4(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestExtractKeywordsIPv6SeparateField(t *testing.T) {
	info := &OfferInfo{}
	extractKeywords(info, "", "1 vCore\n2GB RAM\n20GB NVMe\n1x IPv4\n1x IPv6 /64\n$12/year")
	if info.IPv4 != "1个" || info.IPv6 != "/64" {
		t.Errorf("IPv4/IPv6 = %q/%q, want 1个//64", info.IPv4, info.IPv6)
	}
	// AI 旧式合并写法拆分
	ai := &OfferInfo{IPv4: "1个 + IPv6"}
	extractKeywords(ai, "", "2GB RAM $12/year")
	if ai.IPv4 != "1个" || ai.IPv6 != "有" {
		t.Errorf("合并写法拆分 = %q/%q, want 1个/有", ai.IPv4, ai.IPv6)
	}
	// 明确无 IPv6 不保留旧值
	neg := &OfferInfo{IPv6: "有"}
	extractKeywords(neg, "", "1x IPv4\nNo IPv6\n$12/year")
	if neg.IPv6 != "" {
		t.Errorf("明确无 IPv6 应清空, got %q", neg.IPv6)
	}
}

func TestMultiPlanIPv6NotMixed(t *testing.T) {
	// Servitro 三款各带 1x IPv6 /64
	post := Post{ID: "225852", Title: "Servitro VPS from $12/year in Frankfurt", Author: "Servitro"}
	info := fallbackInfo(post, servitroDetail())
	if len(info.Plans) != 3 {
		t.Fatalf("plans = %d", len(info.Plans))
	}
	for i, p := range info.Plans {
		if p.IPv4 != "1个" || p.IPv6 != "/64" {
			t.Errorf("套餐%d IPv4/IPv6 = %q/%q", i+1, p.IPv4, p.IPv6)
		}
	}
	msg := strings.ReplaceAll(FormatMessage(post, info), zwsp, "")
	if !strings.Contains(msg, "IPv6：/64") {
		t.Errorf("TG 消息缺 IPv6 行: %s", msg)
	}
	payloads := buildNodeAtlasPayloads(post, info, servitroDetail(), time.Time{})
	for i, pl := range payloads {
		if pl.IPv4 == nil || *pl.IPv4 != 1 || pl.IPv6 == nil || *pl.IPv6 != 1 {
			t.Errorf("payload%d ipv4/ipv6 = %v/%v, want 1/1", i+1, pl.IPv4, pl.IPv6)
		}
	}
}

func TestNodeAtlasPayloadIPv6NegationZero(t *testing.T) {
	post := Post{ID: "1", Title: "Example VPS $12/year", Author: "Example"}
	detail := &Detail{Text: "1 vCore 2GB RAM 20GB NVMe 1x IPv4. No IPv6. $12/year"}
	info := fallbackInfo(post, detail)
	p := buildNodeAtlasPayload(post, info, detail)
	if p.IPv6 == nil || *p.IPv6 != 0 {
		t.Errorf("明确无 IPv6 payload 应发 0, got %v", p.IPv6)
	}
	if p.IPv4 == nil || *p.IPv4 != 1 {
		t.Errorf("payload ipv4 = %v, want 1", p.IPv4)
	}
}
