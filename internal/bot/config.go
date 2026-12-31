package bot

// 配置加载：默认值 < 环境变量 < data/config.json（后台保存，优先级最高）。
// 例外：NODEATLAS_URL / NODEATLAS_INGEST_TOKEN 环境变量优先于后台保存值。
//

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
)

// Exit 是一条出口代理配置。
type Exit struct {
	ID      string `json:"id"`
	URL     string `json:"url"`
	Note    string `json:"note"`
	Enabled bool   `json:"enabled"`
}

// Config 是全部生效配置。env 标签为环境变量名，label/group 供后台表单使用。
type Config struct {
	// 提取方式：auto（默认，AI→谷歌翻译→原文）/ ai（仅AI）/ translate（仅翻译）/ none（仅原文）
	ExtractMode string `json:"extract_mode" env:"EXTRACT_MODE" label:"提取方式" group:"AI 提取"`

	// AI（OpenAI 兼容接口）
	AIBaseURL        string `json:"AI_BASE_URL" env:"AI_BASE_URL" label:"接口地址 (Base URL)" group:"AI 提取"`
	AIAPIKey         string `json:"AI_API_KEY" env:"AI_API_KEY" label:"API Key" group:"AI 提取" secret:"true"`
	AIModel          string `json:"AI_MODEL" env:"AI_MODEL" label:"主模型" group:"AI 提取"`
	AIModelFallbacks string `json:"AI_MODEL_FALLBACKS" env:"AI_MODEL_FALLBACKS" label:"备用模型（逗号分隔）" group:"AI 提取"`
	AITimeout        int    `json:"AI_TIMEOUT" env:"AI_TIMEOUT" label:"请求超时（秒）" group:"AI 提取"`
	AIMaxRetries     int    `json:"AI_MAX_RETRIES" env:"AI_MAX_RETRIES" label:"每模型最大尝试次数" group:"AI 提取"`
	AIContentLimit   int    `json:"AI_CONTENT_LIMIT" env:"AI_CONTENT_LIMIT" label:"正文字符上限" group:"AI 提取"`
	AIProxyMode      string `json:"AI_PROXY_MODE" env:"AI_PROXY_MODE"` // 固定 follow，不在后台显示
	AIProxyID        string `json:"AI_PROXY_ID" env:"AI_PROXY_ID"`

	// Telegram
	TGBotToken          string `json:"TG_BOT_TOKEN" env:"TG_BOT_TOKEN" label:"Bot Token" group:"Telegram 推送" secret:"true"`
	TGChatID            string `json:"TG_CHAT_ID" env:"TG_CHAT_ID" label:"Chat ID（频道/群组/用户）" group:"Telegram 推送"`
	TGDisableWebPreview bool   `json:"TG_DISABLE_WEB_PREVIEW" env:"TG_DISABLE_WEB_PREVIEW" label:"禁用链接预览" group:"Telegram 推送"`
	TGProxyMode         string `json:"TG_PROXY_MODE" env:"TG_PROXY_MODE"` // 固定 follow，不在后台显示
	TGProxyID           string `json:"TG_PROXY_ID" env:"TG_PROXY_ID"`

	// NodeAtlas 推送：提取结果同步推一份到 NodeAtlas ingest 接口。
	// 默认开（未配 Token 时只入待推队列，配好后自动补推）；后台 Telegram 页可改，
	// 环境变量 NODEATLAS_URL / NODEATLAS_INGEST_TOKEN 优先于后台保存值。
	NodeAtlasEnabled bool   `json:"NODEATLAS_ENABLED" env:"NODEATLAS_ENABLED" label:"启用 NodeAtlas 推送" group:"NodeAtlas 推送"`
	NodeAtlasURL     string `json:"NODEATLAS_URL" env:"NODEATLAS_URL" label:"NodeAtlas 地址" group:"NodeAtlas 推送"`
	NodeAtlasToken   string `json:"NODEATLAS_INGEST_TOKEN" env:"NODEATLAS_INGEST_TOKEN" label:"Ingest Token" group:"NodeAtlas 推送" secret:"true"`

	// 扫描（以下 4 项不在后台显示，仅环境变量/config.json 可配，默认 Offers/auto/2页）
	LETOffersURL        string `json:"LET_OFFERS_URL" env:"LET_OFFERS_URL"`
	LETCategories       string `json:"LET_CATEGORIES" env:"LET_CATEGORIES"`
	FeedMode            string `json:"FEED_MODE" env:"FEED_MODE"`
	LETMaxPages         int    `json:"LET_MAX_PAGES" env:"LET_MAX_PAGES"`
	PostLookbackDays    int    `json:"POST_LOOKBACK_DAYS" env:"POST_LOOKBACK_DAYS" label:"只处理最近 N 天帖子" group:"扫描"`
	ScanIntervalMin     int    `json:"SCAN_INTERVAL_MIN" env:"SCAN_INTERVAL_MIN" label:"扫描间隔下限（秒）" group:"扫描"`
	ScanIntervalMax     int    `json:"SCAN_INTERVAL_MAX" env:"SCAN_INTERVAL_MAX" label:"扫描间隔上限（秒）" group:"扫描"`
	BlockedSleepSeconds int    `json:"BLOCKED_SLEEP_SECONDS" env:"BLOCKED_SLEEP_SECONDS" label:"全部出口被拦截休眠（秒）" group:"扫描"`
	FetchTimeout        int    `json:"FETCH_TIMEOUT" env:"FETCH_TIMEOUT" label:"抓取单次请求超时（秒）" group:"扫描"`
	FetchDelayMinMS     int    `json:"FETCH_DELAY_MIN_MS" env:"FETCH_DELAY_MIN_MS" label:"详情请求间隔下限（毫秒）" group:"扫描"`
	FetchDelayMaxMS     int    `json:"FETCH_DELAY_MAX_MS" env:"FETCH_DELAY_MAX_MS" label:"详情请求间隔上限（毫秒）" group:"扫描"`
	DetailConcurrency   int    `json:"DETAIL_CONCURRENCY" env:"DETAIL_CONCURRENCY" label:"详情并发数（默认3，最大8）" group:"扫描"`
	MaxPostFailures     int    `json:"MAX_POST_FAILURES" env:"MAX_POST_FAILURES" label:"单帖失败跳过阈值" group:"扫描"`
	RepushOnEdit        bool   `json:"REPUSH_ON_EDIT" env:"REPUSH_ON_EDIT" label:"已推送帖编辑后重推" group:"扫描"`
	SkipNonOffer        bool   `json:"SKIP_NON_OFFER" env:"SKIP_NON_OFFER" label:"跳过非优惠帖（求助/讨论）" group:"扫描"`
	ReplyWatch          bool   `json:"REPLY_WATCH" env:"REPLY_WATCH" label:"回帖补推（活动帖新回复含配置/价格/优惠码时补推）" group:"扫描"`
	ReplyWatchDays      int    `json:"REPLY_WATCH_DAYS" env:"REPLY_WATCH_DAYS" label:"回帖补推窗口天数（0=跟随最近 N 天）" group:"扫描"`

	// 出口代理开关：nil 表示未设置，按现有配置推导（有启用出口则开）。
	// 后台扫描设置页「使用代理」开关保存到 config.json 的 proxy_enabled；
	// 环境变量 PROXY_ENABLED 可配。关 = 全部直连，出口配置保留。
	ProxyEnabled *bool `json:"proxy_enabled" env:"PROXY_ENABLED"`

	// 出口内部参数（不在后台显示，仅环境变量/config.json 可配，保存不丢已存值）
	ExitStrategy       string `json:"EXIT_STRATEGY" env:"EXIT_STRATEGY"`
	ExitPinnedID       string `json:"EXIT_PINNED_ID" env:"EXIT_PINNED_ID"`
	ExitHealthInterval int    `json:"EXIT_HEALTH_INTERVAL" env:"EXIT_HEALTH_INTERVAL"`
	ExitHealthTimeout  int    `json:"EXIT_HEALTH_TIMEOUT" env:"EXIT_HEALTH_TIMEOUT"`
	ExitIPCheckURL     string `json:"EXIT_IP_CHECK_URL" env:"EXIT_IP_CHECK_URL"`
	ExitLETCheckURL    string `json:"EXIT_LET_CHECK_URL" env:"EXIT_LET_CHECK_URL"`

	// 后台（仅环境变量，不在后台页面修改）
	AdminUsername      string `json:"-" env:"ADMIN_USERNAME"`
	AdminPassword      string `json:"-" env:"ADMIN_PASSWORD"`
	AdminHost          string `json:"-" env:"ADMIN_HOST"`
	AdminPort          int    `json:"-" env:"ADMIN_PORT"`
	AdminSessionSecret string `json:"-" env:"ADMIN_SESSION_SECRET"`
	AdminSessionHours  int    `json:"-" env:"ADMIN_SESSION_HOURS"`

	Exits []Exit `json:"exits"`
}

func defaultConfig() *Config {
	return &Config{
		ExtractMode:         "auto",
		AIBaseURL:           "https://api.openai.com/v1",
		AITimeout:           60,
		AIMaxRetries:        2,
		AIContentLimit:      6000,
		AIProxyMode:         "follow",
		TGDisableWebPreview: true,
		TGProxyMode:         "follow",
		NodeAtlasEnabled:    true,
		NodeAtlasURL:        "http://127.0.0.1:9999",
		LETOffersURL:        "https://lowendtalk.com/categories/offers",
		FeedMode:            "auto",
		LETMaxPages:         2,
		PostLookbackDays:    1,
		FetchDelayMinMS:     800,
		FetchDelayMaxMS:     2000,
		DetailConcurrency:   3,
		SkipNonOffer:        true,
		ReplyWatch:          true,
		ScanIntervalMin:     90,
		ScanIntervalMax:     180,
		BlockedSleepSeconds: 1800,
		FetchTimeout:        30,
		MaxPostFailures:     3,
		ExitStrategy:        "direct_first",
		ExitHealthInterval:  1800,
		ExitHealthTimeout:   15,
		ExitIPCheckURL:      "https://api.ipify.org?format=json",
		ExitLETCheckURL:     "https://lowendtalk.com/",
		AdminUsername:       "admin",
		AdminPassword:       "admin",
		AdminHost:           "0.0.0.0",
		AdminPort:           3344,
		AdminSessionHours:   24,
	}
}

// DataDir 返回数据目录（DATA_DIR 环境变量，默认 ./data），不存在则创建。
func DataDir() string {
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "data"
	}
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func configPath() string { return filepath.Join(DataDir(), "config.json") }
func statePath() string  { return filepath.Join(DataDir(), "state.json") }

// FieldMeta 描述一个可在后台编辑的配置字段。
type FieldMeta struct {
	Key    string // 环境变量名 / config.json 键名
	Label  string
	Group  string
	Kind   string // string / int / bool
	Secret bool
	Value  string // 当前生效值（secret 字段不回显，为空）
	IsSet  bool   // secret 字段是否已设置
}

// EditableFields 返回后台可编辑字段元数据（带当前值）。
func (c *Config) EditableFields() []FieldMeta {
	var fields []FieldMeta
	v := reflect.ValueOf(*c)
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		label := f.Tag.Get("label")
		if label == "" {
			continue
		}
		meta := FieldMeta{
			Key:    f.Tag.Get("env"),
			Label:  label,
			Group:  f.Tag.Get("group"),
			Secret: f.Tag.Get("secret") == "true",
		}
		fv := v.Field(i)
		switch fv.Kind() {
		case reflect.Bool:
			meta.Kind = "bool"
			meta.Value = strconv.FormatBool(fv.Bool())
		case reflect.Int:
			meta.Kind = "int"
			meta.Value = strconv.FormatInt(fv.Int(), 10)
		default:
			meta.Kind = "string"
			meta.Value = fv.String()
		}
		meta.IsSet = meta.Value != "" && meta.Value != "0" && meta.Value != "false"
		if meta.Secret {
			meta.Value = "" // 不回显明文
		}
		fields = append(fields, meta)
	}
	return fields
}

func applyEnv(c *Config) {
	v := reflect.ValueOf(c).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		name := t.Field(i).Tag.Get("env")
		if name == "" {
			continue
		}
		raw, ok := os.LookupEnv(name)
		if !ok || raw == "" {
			continue
		}
		fv := v.Field(i)
		switch fv.Kind() {
		case reflect.Bool:
			fv.SetBool(parseBool(raw))
		case reflect.Int:
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
				fv.SetInt(int64(n))
			}
		case reflect.String:
			fv.SetString(raw)
		}
	}
}

func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// envExits 把 EXIT_PROXIES（逗号分隔 URL）转成默认出口列表。
func envExits() []Exit {
	raw := strings.TrimSpace(os.Getenv("EXIT_PROXIES"))
	if raw == "" {
		return nil
	}
	var exits []Exit
	for _, u := range strings.Split(raw, ",") {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		exits = append(exits, Exit{
			ID:      "exit-" + strconv.Itoa(len(exits)+1),
			URL:     u,
			Note:    "环境变量默认出口",
			Enabled: true,
		})
	}
	return exits
}

// readConfigFile 读取 config.json 原始 map。
func readConfigFile() map[string]json.RawMessage {
	data, err := os.ReadFile(configPath())
	if err != nil {
		return map[string]json.RawMessage{}
	}
	m := map[string]json.RawMessage{}
	if json.Unmarshal(data, &m) != nil {
		return map[string]json.RawMessage{}
	}
	return m
}

// LoadConfig 合并默认值、环境变量与 config.json，返回生效配置。
func LoadConfig() *Config {
	cfg := defaultConfig()
	applyEnv(cfg)
	if raw, ok := os.LookupEnv("PROXY_ENABLED"); ok && strings.TrimSpace(raw) != "" {
		on := parseBool(raw)
		cfg.ProxyEnabled = &on
	}
	cfg.Exits = envExits()
	// config.json 覆盖：只覆盖文件中出现的键
	if data, err := os.ReadFile(configPath()); err == nil {
		_ = json.Unmarshal(data, cfg)
		// 兼容 extract_mode 写成 EXTRACT_MODE 的 config.json
		var raw map[string]json.RawMessage
		if json.Unmarshal(data, &raw) == nil {
			if _, ok := raw["extract_mode"]; !ok {
				if v, ok := raw["EXTRACT_MODE"]; ok {
					_ = json.Unmarshal(v, &cfg.ExtractMode)
				}
			}
			if _, ok := raw["proxy_enabled"]; !ok {
				if v, ok := raw["PROXY_ENABLED"]; ok {
					_ = json.Unmarshal(v, &cfg.ProxyEnabled)
				}
			}
		}
	}
	if cfg.Exits == nil {
		cfg.Exits = []Exit{}
	}
	// NodeAtlas 地址/Token：环境变量可覆盖后台保存值（部署侧注入优先），
	// 与其它配置的「config.json 优先」相反，单独在最后重应用。
	if v := strings.TrimSpace(os.Getenv("NODEATLAS_URL")); v != "" {
		cfg.NodeAtlasURL = v
	}
	if v := strings.TrimSpace(os.Getenv("NODEATLAS_INGEST_TOKEN")); v != "" {
		cfg.NodeAtlasToken = v
	}
	return cfg
}

// NodeAtlasTokenEnvLocked 报告 Ingest Token 是否被环境变量锁定：
// NODEATLAS_INGEST_TOKEN 非空时优先覆盖后台保存值，后台生成不生效，
// 删除也只清后台保存值、不改变当前生效 Token。
func NodeAtlasTokenEnvLocked() bool {
	return strings.TrimSpace(os.Getenv("NODEATLAS_INGEST_TOKEN")) != ""
}

var configMu sync.Mutex

// SaveConfigUpdates 把更新合并写入 config.json（保留文件中其它键）。
// updates 的值可以是 string/int/bool/[]Exit 等可 JSON 序列化的值。
func SaveConfigUpdates(updates map[string]any) error {
	configMu.Lock()
	defer configMu.Unlock()
	m := readConfigFile()
	for k, val := range updates {
		raw, err := json.Marshal(val)
		if err != nil {
			return err
		}
		m[k] = raw
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(configPath(), data)
}

func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AIModels 返回主模型 + 备用模型列表（去重、去空）。
func (c *Config) AIModels() []string {
	var models []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			models = append(models, s)
		}
	}
	add(c.AIModel)
	for _, m := range strings.Split(c.AIModelFallbacks, ",") {
		add(m)
	}
	return models
}

// ProxyOn 返回是否使用代理：显式配置（config.json proxy_enabled / env
// PROXY_ENABLED）优先；未设置时有启用出口则开，否则关。
func (c *Config) ProxyOn() bool {
	if c.ProxyEnabled != nil {
		return *c.ProxyEnabled
	}
	for _, e := range c.Exits {
		if e.Enabled {
			return true
		}
	}
	return false
}

// FindExit 按 ID 查找出口。
func (c *Config) FindExit(id string) *Exit {
	for i := range c.Exits {
		if c.Exits[i].ID == id {
			return &c.Exits[i]
		}
	}
	return nil
}

const defaultOffersURL = "https://lowendtalk.com/categories/offers"

// Categories 返回要扫描的分类页 URL 列表：LET_CATEGORIES（逗号分隔）优先；
// 未配置时用 LET_OFFERS_URL（兼容旧配置）。LET_OFFERS_URL 被改成非默认值且
// 不在分类列表中时一并合并扫描；去重、去空、去尾斜杠。
func (c *Config) Categories() []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		u := strings.TrimSuffix(strings.TrimSpace(raw), "/")
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	for _, u := range strings.Split(c.LETCategories, ",") {
		add(u)
	}
	if len(out) == 0 {
		add(c.LETOffersURL)
	} else if strings.TrimSuffix(strings.TrimSpace(c.LETOffersURL), "/") != defaultOffersURL {
		add(c.LETOffersURL)
	}
	if len(out) == 0 {
		out = []string{defaultOffersURL}
	}
	return out
}

// ExtractModeNormalized 返回规范化的提取方式：
// auto（默认）/ ai / translate / none（非法值按 auto）。
func (c *Config) ExtractModeNormalized() string {
	switch strings.ToLower(strings.TrimSpace(c.ExtractMode)) {
	case "ai":
		return "ai"
	case "translate":
		return "translate"
	case "none":
		return "none"
	default:
		return "auto"
	}
}

// FeedModeNormalized 返回规范化的数据源模式：auto / feed / html（非法值按 auto）。
func (c *Config) FeedModeNormalized() string {
	switch strings.ToLower(strings.TrimSpace(c.FeedMode)) {
	case "feed":
		return "feed"
	case "html":
		return "html"
	default:
		return "auto"
	}
}

// MaxPages 返回每分类翻页上限：默认 2，最大钳制 5，<=1 表示只抓第一页。
func (c *Config) MaxPages() int {
	if c.LETMaxPages <= 1 {
		return 1
	}
	if c.LETMaxPages > 5 {
		return 5
	}
	return c.LETMaxPages
}

// Concurrency 返回详情并发数：默认 3，钳制到 1~8。
func (c *Config) Concurrency() int {
	if c.DetailConcurrency < 1 {
		return 1
	}
	if c.DetailConcurrency > 8 {
		return 8
	}
	return c.DetailConcurrency
}

// FetchDelayRange 返回详情请求抖动间隔范围（毫秒）：下限>=0，上限>=下限。
func (c *Config) FetchDelayRange() (int, int) {
	lo, hi := c.FetchDelayMinMS, c.FetchDelayMaxMS
	if lo < 0 {
		lo = 0
	}
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

// ReplyWindowDays 返回回帖补推窗口天数：配置 >0 用配置，否则跟随 lookback。
func (c *Config) ReplyWindowDays() int {
	if c.ReplyWatchDays > 0 {
		return c.ReplyWatchDays
	}
	return c.PostLookbackDays
}
