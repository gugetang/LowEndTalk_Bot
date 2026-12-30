package bot

import (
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
