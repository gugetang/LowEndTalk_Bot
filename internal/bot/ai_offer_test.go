package bot

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestOfferValidateAndIsOfferParsing(t *testing.T) {
	// is_offer=false 本身合格（求助帖无商家/价格）
	info, ok := ParseAIJSON(`{"is_offer":false,"summary":"求助帖"}`)
	if !ok || info.IsOffer || !info.Validate() {
		t.Errorf("非优惠判定应解析且合格: %+v ok=%v", info, ok)
	}
	// is_offer 缺失默认 true（旧模型输出）
	info, ok = ParseAIJSON(`{"merchant":"H","price":"$1/年","summary":"s"}`)
	if !ok || !info.IsOffer || !info.Validate() {
		t.Errorf("缺失 is_offer 应默认 true: %+v", info)
	}
	// 优惠帖商家/价格/套餐至少两项
	if (&OfferInfo{IsOffer: true, Merchant: "H"}).Validate() {
		t.Error("只有商家一项应不合格")
	}
	if !(&OfferInfo{IsOffer: true, Merchant: "H", Price: "$1/年"}).Validate() {
		t.Error("商家+价格应合格")
	}
	if !strings.Contains(aiSystemPrompt, "is_offer") {
		t.Error("提示词应包含 is_offer 说明")
	}
}

func TestLooksLikeOfferAndStrongNonOffer(t *testing.T) {
	if !IsStrongNonOfferTitle("[Request] VPS in Asia") ||
		!IsStrongNonOfferTitle("Looking for a cheap VPS") ||
		!IsStrongNonOfferTitle("[WTB] dedicated server") {
		t.Error("明确求助标题应强判定非优惠")
	}
	if IsStrongNonOfferTitle("ExampleHost | 2GB KVM $12/year") {
		t.Error("优惠标题不应误判")
	}
	if !LooksLikeOffer("Host deal", "2GB RAM $12/year order now") {
		t.Error("含价格/订购信号应像优惠")
	}
	if LooksLikeOffer("Looking for VPS", "budget $5 please") {
		t.Error("求助帖即使提预算也不算优惠")
	}
	if LooksLikeOffer("General discussion", "what do you think about IPv6") {
		t.Error("无价格信号不应像优惠")
	}
	// 非优惠详情样例：规则强判定 + fallback 标记
	body, _ := os.ReadFile("testdata/detail_non_offer.html")
	detail, err := ParseDetail(body, "https://lowendtalk.com/discussion/900300/x")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Author != "seeker" || LooksLikeOffer("Looking for a cheap VPS in Asia", detail.Text) {
		t.Errorf("非优惠样例判断错误: author=%s text=%q", detail.Author, detail.Text)
	}
}

func TestExtractOfferInvalidThenNextModel(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	calls := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		calls[req.Model]++
		content := `{"is_offer":true,"merchant":"OnlyMerchant","summary":"缺价格套餐"}`
		if req.Model == "backup" {
			content = `{"is_offer":true,"merchant":"ExampleHost","plan":"2GB","price":"$12/年","summary":"好"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": content}}},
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
	info := ExtractOffer(context.Background(), cfg, em, Post{Title: "T"}, &Detail{Text: "offer"})
	if info.Source != "ai" || info.Price != "$12/年" || calls["primary"] != 1 || calls["backup"] != 1 {
		t.Errorf("校验不合格应换模型: %+v calls=%v", info, calls)
	}
}

func TestExtractOfferAllInvalidFallbackMarked(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{
				"content": `{"is_offer":true,"merchant":"Only"}`,
			}}},
		})
	}))
	defer server.Close()
	cfg := defaultConfig()
	cfg.AIBaseURL = server.URL + "/v1"
	cfg.AIAPIKey = "test-key"
	cfg.AIModel = "primary"
	cfg.AIMaxRetries = 2
	cfg.ExtractMode = "ai" // 仅AI：全部不合格降级纯文本，不走翻译
	em := &ExitManager{Cfg: cfg, State: LoadState()}
	info := ExtractOffer(context.Background(), cfg, em,
		Post{Title: "Host $12/year"}, &Detail{Text: "2GB KVM $12/year in Frankfurt"})
	if info.Source != "fallback" || !strings.Contains(info.Summary, "Frankfurt") {
		t.Errorf("全部不合格应降级 fallback 并标记: %+v", info)
	}
}

func TestStateBackoffAndPushedMeta(t *testing.T) {
	t.Setenv("DATA_DIR", t.TempDir())
	state := LoadState()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	if FailureBackoff(1) != 5*time.Minute || FailureBackoff(2) != 10*time.Minute ||
		FailureBackoff(3) != 20*time.Minute || FailureBackoff(10) != 2*time.Hour {
		t.Error("退避序列错误")
	}
	state.RecordFailureAt("1", now)
	if state.RetryDue("1", now.Add(4*time.Minute)) || !state.RetryDue("1", now.Add(5*time.Minute)) {
		t.Error("退避到期判断错误")
	}
	// 重载后退避与推送元数据保留（重启不重复推）
	edited := time.Date(2026, 12, 30, 9, 30, 0, 0, time.UTC)
	state.MarkPushedMeta("2", "标题", "https://lowendtalk.com/discussion/2/x", "摘要", ContentHash("body"), edited)
	reloaded := LoadState()
	if !reloaded.IsPushed("2") || reloaded.RetryDue("1", now) {
		t.Error("重载后推送/退避状态丢失")
	}
	record, ok := reloaded.PushedRecordOf("2")
	if !ok || record.ContentHash != ContentHash("body") || record.EditedAt != "2026-12-30T09:30:00Z" {
		t.Errorf("推送元数据错误: %+v", record)
	}
	// 成功推送清除失败与退避
	reloaded.RecordFailureAt("3", now)
	reloaded.MarkPushed("3", "t", "u", "s")
	if reloaded.FailureCount("3") != 0 || !reloaded.RetryDue("3", now) {
		t.Error("推送成功应清除失败/退避")
	}
	if ContentHash("a", "b") == ContentHash("a", "c") || ContentHash("a") != ContentHash("a") {
		t.Error("ContentHash 应稳定且敏感")
	}
}
