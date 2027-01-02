package bot

import (
	"strings"
	"testing"
)

// Lang 2027-01-02 natvps/hopbits：原文四地只显示 Warsaw / 英国。
// 维尔纽斯/梅登黑德/费城不在旧城市库，且地点数被截断。
func TestExtractLocationAllCities(t *testing.T) {
	text := "Locations: Lithuania Vilnius, Poland Warsaw, UK Maidenhead, US Philadelphia and our Vilnius node. " +
		"Also USA - Tampa, Finland - Helsinki."
	got := chineseLocation(extractLocation(text))
	for _, want := range []string{"维尔纽斯", "华沙", "梅登黑德", "费城", "坦帕", "赫尔辛基"} {
		if !strings.Contains(got, want) {
			t.Errorf("地点缺 %s，得到 %q", want, got)
		}
	}
	if strings.Contains(got, "英国") || strings.Contains(got, "立陶宛") {
		t.Errorf("国家被城市覆盖时不应重复显示，得到 %q", got)
	}
}

// 多配置：块外共享地点清单补到每款，块内专属地点不串款。
func TestPlanLocationsSharedAndOwn(t *testing.T) {
	text := "Available in Lithuania Vilnius, Poland Warsaw, UK Maidenhead, US Philadelphia.\n" +
		"Plan A\n2 vCore\n4 GB RAM\n30 GB SSD\n$12.99/mo\n" +
		"Plan B\n4 vCore\n8 GB RAM\n60 GB SSD\n$18.99/mo\n"
	plans := extractPlanBlocks("", text, nil)
	if len(plans) != 2 {
		t.Fatalf("应拆 2 款，得到 %d", len(plans))
	}
	for i, plan := range plans {
		for _, want := range []string{"维尔纽斯", "华沙", "梅登黑德", "费城"} {
			if !strings.Contains(plan.Location, want) {
				t.Errorf("套餐%d 地点缺 %s，得到 %q", i+1, want, plan.Location)
			}
		}
	}
}
