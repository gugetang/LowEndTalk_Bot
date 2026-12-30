package bot

// 谷歌翻译提取：纯文本提取后把标题与正文摘要译成中文再推送，
// 不需要 AI 接口与 Key。走扫描出口策略，失败降级原文不阻塞推送。
// 作者：Alilang

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// translateEndpoint 是谷歌翻译免费接口（gtx 客户端，无需 Key），变量便于测试替换。
var translateEndpoint = "https://translate.googleapis.com/translate_a/single"

// translateMinInterval 是两次翻译请求的最小间隔，串行限速避免被封。
var translateMinInterval = 1200 * time.Millisecond

var (
	translateMu   sync.Mutex
	translateLast time.Time
)

// translateInfo 纯文本提取后翻译标题与摘要；任一翻译失败保留原文，
// 全部失败时等同纯文本降级（Source="fallback"）。
func translateInfo(ctx context.Context, em *ExitManager, post Post, detail *Detail) *OfferInfo {
	info := fallbackInfo(post, detail)
	translated := false
	if title := strings.TrimSpace(post.Title); title != "" {
		if zh, err := googleTranslate(ctx, em, title); err == nil && strings.TrimSpace(zh) != "" {
			info.Title = strings.TrimSpace(zh)
			translated = true
		} else if err != nil {
			log.Printf("谷歌翻译标题失败，保留原文: %v", err)
		}
	}
	if summary := strings.TrimSpace(info.Summary); summary != "" {
		if zh, err := googleTranslate(ctx, em, summary); err == nil && strings.TrimSpace(zh) != "" {
			info.Summary = strings.TrimSpace(zh)
			translated = true
		} else if err != nil {
			log.Printf("谷歌翻译摘要失败，保留原文: %v", err)
		}
	}
	if translated {
		info.Source = "translate"
	}
	return info
}

// googleTranslate 把文本译成简体中文（源语言自动检测）。
// 长文本按约 1000 字分片串行翻译后拼接。
func googleTranslate(ctx context.Context, em *ExitManager, text string) (string, error) {
	var out strings.Builder
	for _, chunk := range splitTranslateChunks(text, 1000) {
		zh, err := googleTranslateChunk(ctx, em, chunk)
		if err != nil {
			return "", err
		}
		out.WriteString(zh)
	}
	return out.String(), nil
}

func googleTranslateChunk(ctx context.Context, em *ExitManager, text string) (string, error) {
	if err := waitTranslateSlot(ctx); err != nil {
		return "", err
	}
	params := url.Values{
		"client": {"gtx"},
		"sl":     {"auto"},
		"tl":     {"zh-CN"},
		"dt":     {"t"},
		"q":      {text},
	}
	endpoint := translateEndpoint + "?" + params.Encode()
	// 跟随扫描出口策略（与抓取同一出口链）
	cands := em.ProxyCandidates("follow", "")
	status, body, _, err := em.DoWithCandidates(cands, 15*time.Second, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", browserHeaders["User-Agent"])
		return req, nil
	})
	if err != nil {
		return "", fmt.Errorf("谷歌翻译请求失败: %w", err)
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("谷歌翻译 HTTP %d", status)
	}
	return parseGoogleTranslate(body)
}

// parseGoogleTranslate 解析 gtx 响应：[[["译文","原文",...],...],...]，拼接各段译文。
func parseGoogleTranslate(body []byte) (string, error) {
	var resp []json.RawMessage
	if err := json.Unmarshal(body, &resp); err != nil || len(resp) == 0 {
		return "", fmt.Errorf("谷歌翻译响应解析失败")
	}
	var segments [][]any
	if err := json.Unmarshal(resp[0], &segments); err != nil {
		return "", fmt.Errorf("谷歌翻译响应解析失败")
	}
	var b strings.Builder
	for _, seg := range segments {
		if len(seg) > 0 {
			if s, ok := seg[0].(string); ok {
				b.WriteString(s)
			}
		}
	}
	if b.Len() == 0 {
		return "", fmt.Errorf("谷歌翻译结果为空")
	}
	return b.String(), nil
}

// waitTranslateSlot 串行限速：两次翻译请求至少间隔 translateMinInterval。
func waitTranslateSlot(ctx context.Context) error {
	translateMu.Lock()
	defer translateMu.Unlock()
	if translateMinInterval > 0 && !translateLast.IsZero() {
		wait := translateMinInterval - time.Since(translateLast)
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
		}
	}
	translateLast = time.Now()
	return nil
}

// splitTranslateChunks 按字数上限分片，优先在空格处断开。
func splitTranslateChunks(text string, limit int) []string {
	runes := []rune(text)
	if len(runes) <= limit {
		return []string{text}
	}
	var chunks []string
	for len(runes) > limit {
		cut := limit
		for cut > limit/2 && runes[cut-1] != ' ' {
			cut--
		}
		if cut <= limit/2 {
			cut = limit
		}
		chunks = append(chunks, string(runes[:cut]))
		runes = runes[cut:]
	}
	if len(runes) > 0 {
		chunks = append(chunks, string(runes))
	}
	return chunks
}
