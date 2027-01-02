package bot

import "testing"

func TestIsNonOrderLink(t *testing.T) {
	nonOrder := []struct{ url, text string }{
		{"https://bgp.tools/as/25846", "BGP"},
		{"https://bgp.he.net/AS25846", ""},
		{"https://www.peeringdb.com/net/123", ""},
		{"https://lg.example.com/", "Looking Glass"},
		{"https://example.com/looking-glass", ""},
		{"https://speedtest.example.com/", ""},
		{"https://status.example.com/", "Status"},
		{"https://example.com/whois/example.com", ""},
		{"https://whois.com/whois/example.com", ""},
		{"https://example.com/network-status", ""},
		{"https://example.com/as/25846", ""},
	}
	for _, c := range nonOrder {
		if !IsNonOrderLink(c.url, c.text) {
			t.Errorf("应判非订购链接: %s", c.url)
		}
	}
	order := []string{
		"https://example.com/cart.php?a=add&pid=188",
		"https://billing.example.com/order/123",
		"https://example.com/vps-hosting",
		"https://status.example.com/cart.php?a=add&pid=1", // 明确订购信号不排除
	}
	for _, u := range order {
		if IsNonOrderLink(u, "Order Now") {
			t.Errorf("不应判非订购链接: %s", u)
		}
	}
}

func TestRankOrderLinksExcludesNonOrder(t *testing.T) {
	links := []Link{
		{URL: "https://bgp.tools/as/25846", Text: "BGP"},
		{URL: "https://lg.cloudnium.example/", Text: "Looking Glass"},
		{URL: "https://cloudnium.example/cart.php?a=add&pid=7", Text: "Order Now"},
	}
	ranked := RankOrderLinks(links, "Cloudnium")
	if len(ranked) != 1 || ranked[0].URL != "https://cloudnium.example/cart.php?a=add&pid=7" {
		t.Fatalf("真订购链接应优先且唯一: %+v", ranked)
	}
	// 只有非订购链接时留空，不拿 BGP 凑购买链接
	only := RankOrderLinks(links[:2], "Cloudnium")
	if len(only) != 0 {
		t.Fatalf("只有非订购链接应为空: %+v", only)
	}
	if isStrongOrderLink(links[0]) || isStrongOrderLink(links[1]) {
		t.Fatal("BGP/LG 不应作配置块锚点")
	}
}
