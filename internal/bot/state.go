package bot

// 运行状态持久化：去重、失败计数、推送历史、engine 状态、出口健康结果。
// 全部存放在 data/state.json，原子写入

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"sort"
	"sync"
	"time"
)

const historyLimit = 100

type PushedRecord struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	PushedAt    string `json:"pushed_at"`
	ContentHash string `json:"content_hash,omitempty"` // 正文+价格相关文本哈希（编辑重推判断）
	EditedAt    string `json:"edited_at,omitempty"`    // 推送时首帖编辑时间 RFC3339
	LastComment string `json:"last_comment,omitempty"` // 回帖补推基线：已见最大回复 ID
	Author      string `json:"author,omitempty"`       // 首帖作者（回帖补推只认楼主）
}

type SeenRecord struct {
	Reason string `json:"reason"`
	At     string `json:"at"`
}

type HistoryRecord struct {
	PostID  string `json:"post_id"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	At      string `json:"at"`
	Summary string `json:"summary,omitempty"`
}

type EngineStatus struct {
	Status      string `json:"status"` // running / sleeping / blocked / idle
	LastScanAt  string `json:"last_scan_at,omitempty"`
	LastResult  string `json:"last_result,omitempty"`
	NextScanAt  string `json:"next_scan_at,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
	TotalPushed int    `json:"total_pushed"`
}

// HealthResult 是一条出口的健康检测结果。
type HealthResult struct {
	OK        bool   `json:"ok"` // IP 查询成功且 LET 可打开
	IP        string `json:"ip,omitempty"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
	LETOK     bool   `json:"let_ok"`
	LETStatus int    `json:"let_status,omitempty"`
	Error     string `json:"error,omitempty"`
	CheckedAt string `json:"checked_at"`
}

// NodeAtlasPending 是一条待补推的 NodeAtlas payload（推送失败/未配置时入队）。
type NodeAtlasPending struct {
	Payload   NodeAtlasPayload `json:"payload"`
	QueuedAt  string           `json:"queued_at"`
	Attempts  int              `json:"attempts,omitempty"`
	LastError string           `json:"last_error,omitempty"`
}

// OfferRecord 是优惠 API 的一条记录（供接收方按 seq 增量拉取）。
type OfferRecord struct {
	Seq       int64            `json:"seq"`
	Payload   NodeAtlasPayload `json:"payload"`
	UpdatedAt string           `json:"updated_at"`
}

type stateData struct {
	Pushed      map[string]PushedRecord  `json:"pushed"`
	Seen        map[string]SeenRecord    `json:"seen"`
	Failures    map[string]int           `json:"failures"`
	NextRetry   map[string]string        `json:"next_retry,omitempty"` // postID -> 下次可重试时间 RFC3339
	History     []HistoryRecord          `json:"history"`
	Engine      EngineStatus             `json:"engine"`
	Health      map[string]*HealthResult `json:"health"`
	RRCounter   int                      `json:"rr_counter"`
	ReplyPushed map[string]string        `json:"reply_pushed,omitempty"` // 回复内容哈希 -> 补推时间
	// NodeAtlasPushed: source_id -> 已成功推送 payload 的内容哈希（去重）
	NodeAtlasPushed map[string]string `json:"nodeatlas_pushed,omitempty"`
	// NodeAtlasPending: source_id -> 待补推 payload（同 id 新内容覆盖旧的）
	NodeAtlasPending map[string]NodeAtlasPending `json:"nodeatlas_pending,omitempty"`
	// Offers: 优惠 API feed（新在后，上限 offerFeedLimit）；OfferSeq 为已分配最大 seq
	Offers      []OfferRecord `json:"offers,omitempty"`
	Subscribers []Subscriber  `json:"subscribers,omitempty"`
	OfferSeq    int64         `json:"offer_seq,omitempty"`
}

// State 是线程安全的状态存储。
type State struct {
	mu   sync.Mutex
	path string
	data stateData
}

// LoadState 从 data/state.json 加载状态（不存在则新建）。
func LoadState() *State {
	s := &State{path: statePath()}
	s.data = stateData{
		Pushed:           map[string]PushedRecord{},
		Seen:             map[string]SeenRecord{},
		Failures:         map[string]int{},
		NextRetry:        map[string]string{},
		Health:           map[string]*HealthResult{},
		ReplyPushed:      map[string]string{},
		NodeAtlasPushed:  map[string]string{},
		NodeAtlasPending: map[string]NodeAtlasPending{},
	}
	s.Reload()
	return s
}

// Reload 重新从磁盘读取（后台读 engine 状态、engine 读健康结果时用）。
func (s *State) Reload() {
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var d stateData
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if d.Pushed != nil {
		s.data.Pushed = d.Pushed
	}
	if d.Seen != nil {
		s.data.Seen = d.Seen
	}
	if d.Failures != nil {
		s.data.Failures = d.Failures
	}
	if d.NextRetry != nil {
		s.data.NextRetry = d.NextRetry
	}
	if d.Health != nil {
		s.data.Health = d.Health
	}
	if d.ReplyPushed != nil {
		s.data.ReplyPushed = d.ReplyPushed
	}
	if d.NodeAtlasPushed != nil {
		s.data.NodeAtlasPushed = d.NodeAtlasPushed
	}
	if d.NodeAtlasPending != nil {
		s.data.NodeAtlasPending = d.NodeAtlasPending
	}
	if d.Offers != nil {
		s.data.Offers = d.Offers
	}
	if d.Subscribers != nil {
		s.data.Subscribers = d.Subscribers
	}
	if d.OfferSeq > s.data.OfferSeq {
		s.data.OfferSeq = d.OfferSeq
	}
	// 旧推送模型遗留的待推 payload 播种进 feed，拉取方不丢历史优惠。
	if len(s.data.Offers) == 0 && len(s.data.NodeAtlasPending) > 0 {
		items := make([]NodeAtlasPending, 0, len(s.data.NodeAtlasPending))
		for _, it := range s.data.NodeAtlasPending {
			items = append(items, it)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].QueuedAt < items[j].QueuedAt })
		for _, it := range items {
			s.data.OfferSeq++
			s.data.Offers = append(s.data.Offers, OfferRecord{Seq: s.data.OfferSeq, Payload: it.Payload, UpdatedAt: it.QueuedAt})
		}
	}
	s.data.History = d.History
	s.data.Engine = d.Engine
	s.data.RRCounter = d.RRCounter
}

func (s *State) saveLocked() {
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return
	}
	_ = writeFileAtomic(s.path, raw)
}

func nowISO() string { return time.Now().UTC().Format(time.RFC3339) }

// IsProcessed 判断帖子是否已推送或已处理跳过（去重）。
func (s *State) IsProcessed(postID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, pushed := s.data.Pushed[postID]
	_, seen := s.data.Seen[postID]
	return pushed || seen
}

// FailureCount 返回帖子已失败次数。
func (s *State) FailureCount(postID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Failures[postID]
}

// MarkPushed 记录已推送并写入历史。
func (s *State) MarkPushed(postID, title, url, summary string) {
	s.MarkPushedMeta(postID, title, url, summary, "", time.Time{})
}

// MarkPushedMeta 同 MarkPushed，并记录正文哈希与编辑时间（编辑重推判断用）。
func (s *State) MarkPushedMeta(postID, title, url, summary, contentHash string, editedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := nowISO()
	record := PushedRecord{Title: title, URL: url, PushedAt: at, ContentHash: contentHash}
	// 编辑重推不重置回帖基线/作者，否则旧回复会被当新回复再补推
	if old, ok := s.data.Pushed[postID]; ok {
		record.LastComment = old.LastComment
		record.Author = old.Author
	}
	if !editedAt.IsZero() {
		record.EditedAt = editedAt.UTC().Format(time.RFC3339)
	}
	s.data.Pushed[postID] = record
	delete(s.data.Seen, postID)
	delete(s.data.Failures, postID)
	delete(s.data.NextRetry, postID)
	s.data.History = append([]HistoryRecord{
		{PostID: postID, Title: title, URL: url, At: at, Summary: summary},
	}, s.data.History...)
	if len(s.data.History) > historyLimit {
		s.data.History = s.data.History[:historyLimit]
	}
	s.data.Engine.TotalPushed = len(s.data.Pushed)
	s.saveLocked()
}

// MarkSeen 记录已处理但未推送（如超出时间窗口、失败次数达上限）。
func (s *State) MarkSeen(postID, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Seen[postID] = SeenRecord{Reason: reason, At: nowISO()}
	s.saveLocked()
}

// RecordFailure 累加失败次数、设置退避重试时间并返回新值。
func (s *State) RecordFailure(postID string) int {
	return s.RecordFailureAt(postID, time.Now())
}

// RecordFailureAt 同 RecordFailure，now 可注入（测试用）。
// 退避：5min * 2^(n-1)，上限 2h。
func (s *State) RecordFailureAt(postID string, now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.NextRetry == nil {
		s.data.NextRetry = map[string]string{}
	}
	s.data.Failures[postID]++
	n := s.data.Failures[postID]
	s.data.NextRetry[postID] = now.Add(FailureBackoff(n)).UTC().Format(time.RFC3339)
	s.saveLocked()
	return n
}

// FailureBackoff 返回第 n 次失败后的退避时长：5min 起翻倍，上限 2h。
func FailureBackoff(n int) time.Duration {
	if n < 1 {
		n = 1
	}
	backoff := 5 * time.Minute
	for i := 1; i < n && backoff < 2*time.Hour; i++ {
		backoff *= 2
	}
	if backoff > 2*time.Hour {
		backoff = 2 * time.Hour
	}
	return backoff
}

// NextRetryAt 返回帖子下次可重试时间（无记录为零值）。
func (s *State) NextRetryAt(postID string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, _ := time.Parse(time.RFC3339, s.data.NextRetry[postID])
	return t
}

// RetryDue 判断帖子是否已到可重试时间（无退避记录视为可重试）。
func (s *State) RetryDue(postID string, now time.Time) bool {
	next := s.NextRetryAt(postID)
	return next.IsZero() || !now.Before(next)
}

// IsPushed 判断帖子是否已推送。
func (s *State) IsPushed(postID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data.Pushed[postID]
	return ok
}

// PushedRecordOf 返回已推送记录副本。
func (s *State) PushedRecordOf(postID string) (PushedRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.data.Pushed[postID]
	return record, ok
}

// UpdatePushedMeta 只更新已推送记录的哈希/编辑时间基线，不写历史、不改推送时间
// （旧记录无哈希时建立基线，避免开启重推后批量误重推）。
func (s *State) UpdatePushedMeta(postID, contentHash string, editedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.data.Pushed[postID]
	if !ok {
		return
	}
	record.ContentHash = contentHash
	if !editedAt.IsZero() {
		record.EditedAt = editedAt.UTC().Format(time.RFC3339)
	}
	s.data.Pushed[postID] = record
	s.saveLocked()
}

// ContentHash 计算正文内容的稳定哈希（编辑重推判断用）。
func ContentHash(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SetEngine 更新 engine 状态字段。
func (s *State) SetEngine(mut func(*EngineStatus)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mut(&s.data.Engine)
	s.data.Engine.UpdatedAt = nowISO()
	s.data.Engine.TotalPushed = len(s.data.Pushed)
	s.saveLocked()
}

// Engine 返回 engine 状态副本。
func (s *State) Engine() EngineStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Engine
}

// History 返回最近推送历史（新在前）。
func (s *State) History() []HistoryRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HistoryRecord, len(s.data.History))
	copy(out, s.data.History)
	return out
}

// SetHealth 保存一条出口的健康检测结果。
func (s *State) SetHealth(exitID string, r *HealthResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.Health[exitID] = r
	s.saveLocked()
}

// HealthOf 返回一条出口的健康检测结果（无记录返回 nil）。
func (s *State) HealthOf(exitID string) *HealthResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Health[exitID]
}

// Stats 返回后台日志页用的计数：已推送 / 已跳过 / 失败待重试 / 历史条数。
func (s *State) Stats() (pushed, seen, failures, history int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.data.Pushed), len(s.data.Seen), len(s.data.Failures), len(s.data.History)
}

// NextRR 取下一个轮询计数并持久化（round_robin 策略跨扫描轮换）。
func (s *State) NextRR() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.data.RRCounter
	s.data.RRCounter++
	s.saveLocked()
	return n
}

// IsReplyPushed 判断回复（内容哈希）是否已补推。
func (s *State) IsReplyPushed(hash string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.data.ReplyPushed[hash]
	return ok
}

// MarkReplyPushed 记录回复已补推并写历史。
func (s *State) MarkReplyPushed(hash, postID, title, url, summary string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.ReplyPushed == nil {
		s.data.ReplyPushed = map[string]string{}
	}
	at := nowISO()
	s.data.ReplyPushed[hash] = at
	s.data.History = append([]HistoryRecord{
		{PostID: postID, Title: title, URL: url, At: at, Summary: summary},
	}, s.data.History...)
	if len(s.data.History) > historyLimit {
		s.data.History = s.data.History[:historyLimit]
	}
	s.saveLocked()
}

// UpdateReplyBaseline 更新已推送帖的回帖基线与作者（不写历史）。
func (s *State) UpdateReplyBaseline(postID, lastComment, author string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.data.Pushed[postID]
	if !ok {
		return
	}
	if lastComment != "" {
		record.LastComment = lastComment
	}
	if author != "" {
		record.Author = author
	}
	s.data.Pushed[postID] = record
	s.saveLocked()
}

// --- NodeAtlas 推送去重与待推队列 ---

const nodeAtlasPendingLimit = 100 // 待推队列上限，超出丢最旧的

// NodeAtlasHashOf 返回某 source_id 已成功推送 payload 的哈希（未推过为空）。
func (s *State) NodeAtlasHashOf(sourceID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.NodeAtlasPushed[sourceID]
}

// MarkNodeAtlasPushed 记录已成功推送并移出待推队列。
func (s *State) MarkNodeAtlasPushed(sourceID, hash string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.NodeAtlasPushed == nil {
		s.data.NodeAtlasPushed = map[string]string{}
	}
	s.data.NodeAtlasPushed[sourceID] = hash
	delete(s.data.NodeAtlasPending, sourceID)
	s.saveLocked()
}

// QueueNodeAtlas 把 payload 入待推队列：同 source_id 新内容覆盖旧的
// （保留首次入队时间与尝试次数）；队列超上限丢最旧的。
func (s *State) QueueNodeAtlas(payload NodeAtlasPayload, lastError string) {
	if payload.SourceID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data.NodeAtlasPending == nil {
		s.data.NodeAtlasPending = map[string]NodeAtlasPending{}
	}
	item, exists := s.data.NodeAtlasPending[payload.SourceID]
	if !exists {
		item.QueuedAt = nowISO()
	}
	item.Payload = payload
	item.LastError = lastError
	s.data.NodeAtlasPending[payload.SourceID] = item
	for len(s.data.NodeAtlasPending) > nodeAtlasPendingLimit {
		oldestID, oldestAt := "", ""
		for id, it := range s.data.NodeAtlasPending {
			if id == payload.SourceID {
				continue
			}
			if oldestID == "" || it.QueuedAt < oldestAt {
				oldestID, oldestAt = id, it.QueuedAt
			}
		}
		if oldestID == "" {
			break
		}
		delete(s.data.NodeAtlasPending, oldestID)
	}
	s.saveLocked()
}

// NodeAtlasPendingList 返回待推队列副本（按入队时间旧到新）。
func (s *State) NodeAtlasPendingList() []NodeAtlasPending {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]NodeAtlasPending, 0, len(s.data.NodeAtlasPending))
	for _, item := range s.data.NodeAtlasPending {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].QueuedAt < out[j].QueuedAt })
	return out
}

// DropNodeAtlasPending 移出待推队列（已推/过期时用）。
func (s *State) DropNodeAtlasPending(sourceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.NodeAtlasPending[sourceID]; !ok {
		return
	}
	delete(s.data.NodeAtlasPending, sourceID)
	s.saveLocked()
}

// RecordNodeAtlasAttempt 记录一次补推失败（尝试次数+最近错误）。
func (s *State) RecordNodeAtlasAttempt(sourceID, lastError string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.data.NodeAtlasPending[sourceID]
	if !ok {
		return
	}
	item.Attempts++
	item.LastError = lastError
	s.data.NodeAtlasPending[sourceID] = item
	s.saveLocked()
}

const offerFeedLimit = 200

// RecordOffer 把一条优惠记入 API feed：同 source_id 同内容不重复记，
// 内容变化更新原记录并分配新 seq（拉取方增量拿到更新）。返回是否记录/更新。
func (s *State) RecordOffer(payload NodeAtlasPayload) bool {
	if payload.SourceID == "" {
		return false
	}
	hash := nodeAtlasHash(payload)
	s.mu.Lock()
	if s.data.NodeAtlasPushed == nil {
		s.data.NodeAtlasPushed = map[string]string{}
	}
	if s.data.NodeAtlasPushed[payload.SourceID] == hash {
		s.mu.Unlock()
		return false
	}
	s.data.NodeAtlasPushed[payload.SourceID] = hash
	delete(s.data.NodeAtlasPending, payload.SourceID)
	s.data.OfferSeq++
	rec := OfferRecord{Seq: s.data.OfferSeq, Payload: payload, UpdatedAt: nowISO()}
	for i := range s.data.Offers {
		if s.data.Offers[i].Payload.SourceID == payload.SourceID {
			s.data.Offers = append(s.data.Offers[:i], s.data.Offers[i+1:]...)
			break
		}
	}
	s.data.Offers = append(s.data.Offers, rec)
	if len(s.data.Offers) > offerFeedLimit {
		s.data.Offers = s.data.Offers[len(s.data.Offers)-offerFeedLimit:]
	}
	s.saveLocked()
	s.mu.Unlock()
	broadcastOffer(rec) // 提取后立即实时推送给已连接接收方
	return true
}

// OffersSince 返回 seq 大于 since 的优惠（旧到新）与当前最大 seq。
func (s *State) OffersSince(since int64, limit int) ([]OfferRecord, int64) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []OfferRecord{}
	for _, rec := range s.data.Offers {
		if rec.Seq > since {
			out = append(out, rec)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, s.data.OfferSeq
}
