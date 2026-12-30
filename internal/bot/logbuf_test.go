package bot

import (
	"fmt"
	"strings"
	"testing"
)

func TestLogRingBuffer(t *testing.T) {
	b := &logRingBuffer{}
	for i := 0; i < logBufferMaxLines+10; i++ {
		fmt.Fprintf(b, "line %d\n", i)
	}
	if len(b.lines) != logBufferMaxLines {
		t.Fatalf("lines=%d want %d", len(b.lines), logBufferMaxLines)
	}
	if b.lines[0] != "line 10" {
		t.Fatalf("first=%q", b.lines[0])
	}
	// 半行拼接
	_, _ = b.Write([]byte("par"))
	_, _ = b.Write([]byte("tial\n"))
	if got := b.lines[len(b.lines)-1]; got != "partial" {
		t.Fatalf("partial=%q", got)
	}
}

func TestRuntimeLogsCaptured(t *testing.T) {
	runtimeLogs.Write([]byte("2026/12/30 16:00:00 测试日志行\n"))
	lines := RuntimeLogLines()
	if len(lines) == 0 || !strings.Contains(lines[len(lines)-1], "测试日志行") {
		t.Fatalf("lines=%v", lines)
	}
}
