package bot

// 运行日志环形缓冲：log 包输出同时写 stderr（docker logs）和内存缓冲，
// 后台 /logs 页可直接查看最近日志。作者：Alilang

import (
	"io"
	"log"
	"os"
	"strings"
	"sync"
)

const logBufferMaxLines = 500

type logRingBuffer struct {
	mu    sync.Mutex
	lines []string
	part  string // 未以换行结尾的半行
}

var runtimeLogs = &logRingBuffer{}

func init() {
	log.SetOutput(io.MultiWriter(os.Stderr, runtimeLogs))
}

func (b *logRingBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := b.part + string(p)
	parts := strings.Split(text, "\n")
	b.part = parts[len(parts)-1]
	for _, line := range parts[:len(parts)-1] {
		b.lines = append(b.lines, strings.TrimRight(line, "\r"))
	}
	if len(b.lines) > logBufferMaxLines {
		b.lines = append([]string(nil), b.lines[len(b.lines)-logBufferMaxLines:]...)
	}
	return len(p), nil
}

// RuntimeLogLines 返回最近运行日志（旧到新，最多 500 行）。
func RuntimeLogLines() []string {
	runtimeLogs.mu.Lock()
	defer runtimeLogs.mu.Unlock()
	out := append([]string(nil), runtimeLogs.lines...)
	if runtimeLogs.part != "" {
		out = append(out, runtimeLogs.part)
	}
	return out
}
