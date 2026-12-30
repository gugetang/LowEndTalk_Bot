package bot

import "testing"

func TestStateDedupAndFailures(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	state := LoadState()

	if state.IsProcessed("900001") {
		t.Fatal("新帖不应被标记已处理")
	}
	state.MarkPushed("900001", "标题", "https://lowendtalk.com/discussion/900001/x", "摘要")
	if !state.IsProcessed("900001") {
		t.Fatal("已推送帖子应去重")
	}
	state.MarkSeen("900002", "超出时间窗口")
	if !state.IsProcessed("900002") {
		t.Fatal("已跳过帖子应去重")
	}
	if n := state.RecordFailure("900003"); n != 1 {
		t.Fatalf("失败计数应为 1，得到 %d", n)
	}
	if n := state.RecordFailure("900003"); n != 2 {
		t.Fatalf("失败计数应为 2，得到 %d", n)
	}

	// 重新加载后状态保留（持久化到 state.json）
	reloaded := LoadState()
	if !reloaded.IsProcessed("900001") || !reloaded.IsProcessed("900002") {
		t.Error("重载后去重状态丢失")
	}
	if reloaded.FailureCount("900003") != 2 {
		t.Error("重载后失败计数丢失")
	}
	history := reloaded.History()
	if len(history) != 1 || history[0].PostID != "900001" {
		t.Errorf("推送历史错误: %+v", history)
	}
	if reloaded.Engine().TotalPushed != 1 {
		t.Errorf("累计推送应为 1，得到 %d", reloaded.Engine().TotalPushed)
	}
}
