package bot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseAIJSON(t *testing.T) {
	info, ok := ParseAIJSON("```json\n{\"merchant\":\"ExampleHost\",\"price\":\"$12/年\",\"summary\":\"摘要\"}\n```")
	if !ok || info.Merchant != "ExampleHost" || info.Price != "$12/年" {
		t.Fatalf("代码围栏 JSON 解析失败: %+v ok=%v", info, ok)
	}
	if _, ok := ParseAIJSON("这不是 JSON"); ok {
		t.Error("非 JSON 应解析失败")
	}
	if _, ok := ParseAIJSON(`{"merchant":"","summary":""}`); ok {
		t.Error("空字段应解析失败")
	}
}

func TestExtractOfferFallbackWithoutAI(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	cfg := defaultConfig() // 无 API Key
	cfg.ExtractMode = "ai" // 仅AI：无 Key 降级纯文本，不走翻译
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	detail := &Detail{
		Text:  "Great VPS deal in Frankfurt, 2GB RAM.",
		Links: []string{"https://lowendtalk.com/x", "https://host.test/cart.php?pid=1"},
	}
	info := ExtractOffer(context.Background(), cfg, em, Post{Title: "T"}, detail)
	if info.Source != "fallback" || !strings.Contains(info.Summary, "Frankfurt") {
		t.Errorf("应降级为纯文本摘要: %+v", info)
	}
	if info.OrderURL != "https://host.test/cart.php?pid=1" {
		t.Errorf("应猜测订购链接: %s", info.OrderURL)
	}
}

func TestExtractOfferWithMockAIAndFallbackModel(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls[req.Model]++
		if req.Model == "primary" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{
					"content": `{"merchant":"ExampleHost","plan":"2GB KVM","price":"$12/年","coupon":"LET2026","order_url":"https://host.test/order","risk":"续费涨价","summary":"法兰克福特价"}`,
				}},
			},
		})
	}))
	defer server.Close()

	cfg := defaultConfig()
	cfg.AIBaseURL = server.URL + "/v1"
	cfg.AIAPIKey = "test-key"
	cfg.AIModel = "primary"
	cfg.AIModelFallbacks = "backup"
	cfg.AIMaxRetries = 1
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	info := ExtractOffer(context.Background(), cfg, em,
		Post{Title: "T", URL: "https://lowendtalk.com/discussion/1/x"},
		&Detail{Text: "offer text"})
	if info.Source != "ai" || info.Merchant != "ExampleHost" || info.Coupon != "LET2026" {
		t.Fatalf("备用模型提取失败: %+v calls=%v", info, calls)
	}
	if calls["primary"] != 1 || calls["backup"] != 1 {
		t.Errorf("模型调用次数错误: %v", calls)
	}
}
