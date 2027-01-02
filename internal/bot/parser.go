package bot

// LowEndTalk 页面解析：分类列表页（标题/作者/浏览/回复/最后回复/置顶/分页）
// 与帖子详情页首帖正文（表格/图片/链接结构化、编辑时间、订购链接排序）。
// 基于 golang.org/x/net/html

import (
	"bytes"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Post 是列表页或 RSS feed 解析出的一条帖子。
type Post struct {
	ID          string
	Title       string
	URL         string
	Author      string
	PostedAt    time.Time // 发帖时间；列表页通常没有（零值），feed/详情页有
	LastReplyAt time.Time // 最后回复时间（列表页）
	Views       int       // 浏览数，0 表示未能解析
	Comments    int       // 回复数，0 表示未能解析
	Pinned      bool      // 置顶/公告帖
	Closed      bool      // 已关闭帖
	Category    string    // 来源分类页 URL 或 feed 分类名
	Summary     string    // feed 正文摘要（纯文本），列表页为空
}

// EffectiveTime 返回用于时间窗口判断的时间：优先发帖时间，其次最后回复。
func (p Post) EffectiveTime() time.Time {
	if !p.PostedAt.IsZero() {
		return p.PostedAt
	}
	return p.LastReplyAt
}

// ListPage 是列表页解析结果（含分页信息）。
type ListPage struct {
	Posts   []Post
	NextURL string // 下一页绝对地址，无则为空
	MaxPage int    // 分页链接中的最大页码，未知为 0
	Page    int    // 当前页码（由 baseURL 推断，第一页为 1）
}

var discussionRe = regexp.MustCompile(`/discussion/(\d+)`)
var pageRe = regexp.MustCompile(`/p(\d+)/?$`)

// ParseList 解析分类列表页 HTML，返回帖子列表（按页面顺序去重）。
func ParseList(body []byte, baseURL string) ([]Post, error) {
	page, err := ParseListPage(body, baseURL)
	if err != nil {
		return nil, err
	}
	return page.Posts, nil
}

// ParseListPage 解析列表页并返回分页信息。
func ParseListPage(body []byte, baseURL string) (*ListPage, error) {
	return ParseListPageAt(body, baseURL, time.Now())
}

// ParseListPageAt 同 ParseListPage，now 用于解析相对时间（"3 hours ago"）。
func ParseListPageAt(body []byte, baseURL string, now time.Time) (*ListPage, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	base, _ := url.Parse(baseURL)
	result := &ListPage{Page: currentPage(base)}
	seen := map[string]bool{}

	addPost := func(post Post) {
		if post.ID == "" || post.Title == "" || seen[post.ID] {
			return
		}
		seen[post.ID] = true
		result.Posts = append(result.Posts, post)
	}

	// 主路径：逐个帖子容器 li（id=Discussion_<id> 或 class 含 ItemDiscussion）。
	walk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "li" {
			return
		}
		if !strings.HasPrefix(attr(n, "id"), "Discussion_") && !hasClass(n, "ItemDiscussion") {
			return
		}
		if post, ok := parseListItem(n, base, now); ok {
			addPost(post)
		}
	})
	// 兜底：没有容器结构时按旧方式找 a.Title。
	if len(result.Posts) == 0 {
		walk(doc, func(n *html.Node) {
			if n.Type != html.ElementNode || n.Data != "a" || !hasClass(n, "Title") {
				return
			}
			href := attr(n, "href")
			m := discussionRe.FindStringSubmatch(href)
			if m == nil {
				return
			}
			post := Post{ID: m[1], Title: strings.TrimSpace(textContent(n)), URL: resolveURL(base, href)}
			if container := ancestor(n, "li"); container != nil {
				fillListMeta(&post, container, now)
			}
			addPost(post)
		})
	}

	result.NextURL, result.MaxPage = parsePagination(doc, base, result.Page)
	return result, nil
}

// parseListItem 解析一个帖子容器 li。真实 LET 标题是 div.Title > a，
// 旧版/合成页是 a.Title，两种都认。
func parseListItem(container *html.Node, base *url.URL, now time.Time) (Post, bool) {
	var titleLink *html.Node
	walk(container, func(n *html.Node) {
		if titleLink != nil || n.Type != html.ElementNode || n.Data != "a" {
			return
		}
		if !discussionRe.MatchString(attr(n, "href")) {
			return
		}
		if hasClass(n, "Title") || hasAncestorClass(n, "Title") {
			titleLink = n
		}
	})
	if titleLink == nil {
		return Post{}, false
	}
	href := attr(titleLink, "href")
	m := discussionRe.FindStringSubmatch(href)
	post := Post{
		ID:    m[1],
		Title: strings.TrimSpace(textContent(titleLink)),
		URL:   resolveURL(base, href),
	}
	fillListMeta(&post, container, now)
	return post, true
}

// fillListMeta 从列表项容器提取作者/浏览/回复/时间/置顶/关闭标记。
func fillListMeta(post *Post, container *html.Node, now time.Time) {
	post.Author = extractAuthor(container)
	post.Views = extractCount(container, "ViewCount")
	post.Comments = extractCount(container, "CommentCount")
	post.Pinned = hasClass(container, "Announcement") || hasClass(container, "Pinned") ||
		hasClass(container, "Sticky") || hasDescendantClass(container, "Tag-Announcement") ||
		hasDescendantClass(container, "Tag-Pinned") || hasDescendantClass(container, "Announcement")
	post.Closed = hasClass(container, "Closed") || hasDescendantClass(container, "Tag-Closed")

	walk(container, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "time" {
			return
		}
		t := extractTimeNode(n, now)
		if t.IsZero() {
			return
		}
		if hasAncestorClass(n, "LastCommentDate") {
			if post.LastReplyAt.IsZero() {
				post.LastReplyAt = t
			}
		} else if post.PostedAt.IsZero() {
			post.PostedAt = t
		}
	})
}

func extractAuthor(container *html.Node) string {
	author := ""
	walk(container, func(n *html.Node) {
		if author != "" || n.Type != html.ElementNode || !hasClass(n, "DiscussionAuthor") {
			return
		}
		walk(n, func(inner *html.Node) {
			if author == "" && inner.Type == html.ElementNode && inner.Data == "a" {
				author = strings.TrimSpace(textContent(inner))
			}
		})
	})
	return author
}

// extractCount 取 ViewCount/CommentCount 的精确数：优先 span.Number 的
// title 属性（"48,359 views"），无 title 时解析正文的 48.4K 形式。
func extractCount(container *html.Node, class string) int {
	count := 0
	walk(container, func(n *html.Node) {
		if count != 0 || n.Type != html.ElementNode || !hasClass(n, class) {
			return
		}
		walk(n, func(inner *html.Node) {
			if count != 0 || inner.Type != html.ElementNode || !hasClass(inner, "Number") {
				return
			}
			if title := attr(inner, "title"); title != "" {
				count = parseCountText(title)
			}
			if count == 0 {
				count = parseCountText(textContent(inner))
			}
		})
		if count == 0 {
			count = parseCountText(textContent(n))
		}
	})
	return count
}

var countRe = regexp.MustCompile(`([\d,]+(?:\.\d+)?)\s*([KkMm])?`)

// parseCountText 解析 "48,359 views" / "48.4K" / "1.2M" / "592" 形式的计数。
func parseCountText(s string) int {
	m := countRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return 0
	}
	num, err := strconv.ParseFloat(strings.ReplaceAll(m[1], ",", ""), 64)
	if err != nil {
		return 0
	}
	switch m[2] {
	case "K", "k":
		num *= 1000
	case "M", "m":
		num *= 1000000
	}
	return int(num + 0.5)
}

// parsePagination 从分页链接提取下一页 URL 与最大页码。
// 只认与当前分类同路径的 /pN 链接，避免误认帖子分页（/discussion/<id>/p1）。
func parsePagination(doc *html.Node, base *url.URL, current int) (string, int) {
	if base == nil {
		return "", 0
	}
	categoryPath := strings.TrimSuffix(base.Path, "/")
	if m := pageRe.FindStringSubmatch(categoryPath); m != nil {
		categoryPath = strings.TrimSuffix(categoryPath, "/p"+m[1])
	}
	maxPage := 0
	nextPage := 0
	nextURL := ""
	walk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "a" {
			return
		}
		href := resolveURL(base, attr(n, "href"))
		if href == "" {
			return
		}
		u, err := url.Parse(href)
		if err != nil || u.Host != base.Host {
			return
		}
		path := strings.TrimSuffix(u.Path, "/")
		m := pageRe.FindStringSubmatch(path)
		if m == nil || strings.TrimSuffix(path, "/p"+m[1]) != categoryPath {
			return
		}
		page, err := strconv.Atoi(m[1])
		if err != nil || page < 1 {
			return
		}
		if page > maxPage {
			maxPage = page
		}
		if page > current && (nextPage == 0 || page < nextPage) {
			nextPage = page
			nextURL = href
		}
	})
	return nextURL, maxPage
}

func currentPage(base *url.URL) int {
	if base == nil {
		return 1
	}
	if m := pageRe.FindStringSubmatch(strings.TrimSuffix(base.Path, "/")); m != nil {
		if page, err := strconv.Atoi(m[1]); err == nil && page > 0 {
			return page
		}
	}
	return 1
}

// Link 是正文中的一条结构化链接。
type Link struct {
	URL  string
	Text string
}

// Detail 是帖子详情页解析结果。
type Detail struct {
	Text        string    // 首帖正文纯文本（去签名/引用，表格/图片/链接保留结构）
	Links       []string  // 首帖正文链接 URL（绝对地址，去重，兼容旧调用方）
	LinkDetails []Link    // 同上，带链接文字
	OrderLinks  []Link    // 订购链接候选，按可能性排序（首选在前）
	Author      string    // 首帖作者
	PostedAt    time.Time // 首帖发布时间
	EditedAt    time.Time // 首帖最后编辑时间（无编辑标记为零值）
	Pinned      bool
	Closed      bool
	Replies     []Reply // 本页回复（不含首帖）
	MaxPage     int     // 详情分页最大页码，未知为 0
	FromReply   bool    // Text 是楼主回复正文（回帖补推）：提取只认回复本身，
	// 帖子标题仅作商家/展示背景，标题里的旧价格/旧配置不得参与提取
}

// Reply 是详情页一条回复。
type Reply struct {
	ID         string // Comment_<id> 的数字部分
	Author     string
	PostedAt   time.Time
	Text       string
	Links      []string
	OrderLinks []Link
	URL        string // 回复直达链接（/discussion/comment/<id>/#Comment_<id>）
}

// ParseDetail 解析帖子详情页，取首帖正文、链接、作者与时间。
func ParseDetail(body []byte, baseURL string) (*Detail, error) {
	return ParseDetailAt(body, baseURL, time.Now())
}

// ParseDetailAt 同 ParseDetail，now 用于解析相对时间。
func ParseDetailAt(body []byte, baseURL string, now time.Time) (*Detail, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	base, _ := url.Parse(baseURL)
	detail := &Detail{}

	// 首帖容器：id=Discussion_<id> 或 class 含 ItemDiscussion（真实 LET 是 div）。
	var scope *html.Node
	walk(doc, func(n *html.Node) {
		if scope != nil || n.Type != html.ElementNode {
			return
		}
		if strings.HasPrefix(attr(n, "id"), "Discussion_") || hasClass(n, "ItemDiscussion") {
			scope = n
		}
	})
	if scope == nil {
		scope = doc
	}
	detail.Pinned = hasClass(scope, "Announcement") || hasClass(scope, "Pinned") ||
		hasDescendantClass(scope, "Tag-Announcement")
	detail.Closed = hasClass(scope, "Closed") || hasDescendantClass(scope, "Tag-Closed")
	detail.Author = extractDetailAuthor(scope)

	// 首帖时间：DiscussionMeta/DateCreated 内的 time 优先，否则 scope 内第一个 time。
	var fallbackTime time.Time
	walk(scope, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		if hasClass(n, "DateUpdated") && detail.EditedAt.IsZero() {
			detail.EditedAt = parseEditedTitle(attr(n, "title"))
			if detail.EditedAt.IsZero() {
				detail.EditedAt = extractTimeNode(n, now)
			}
		}
		if n.Data != "time" {
			return
		}
		t := extractTimeNode(n, now)
		if t.IsZero() {
			return
		}
		if fallbackTime.IsZero() {
			fallbackTime = t
		}
		if detail.PostedAt.IsZero() &&
			(hasAncestorClass(n, "DateCreated") || hasAncestorClass(n, "DiscussionMeta")) {
			detail.PostedAt = t
		}
	})
	if detail.PostedAt.IsZero() {
		detail.PostedAt = fallbackTime
	}

	// 首帖正文：scope 内第一个 class 含 Message 的元素。
	var message *html.Node
	walk(scope, func(n *html.Node) {
		if message == nil && n.Type == html.ElementNode && hasClass(n, "Message") {
			message = n
		}
	})
	if message != nil {
		detail.Text = cleanText(renderText(message, base))
		linkSeen := map[string]bool{}
		collectLinks(message, base, func(link Link) {
			if link.URL == "" || linkSeen[link.URL] {
				return
			}
			linkSeen[link.URL] = true
			detail.Links = append(detail.Links, link.URL)
			detail.LinkDetails = append(detail.LinkDetails, link)
		})
		detail.OrderLinks = RankOrderLinks(detail.LinkDetails, detail.Author)
	}
	detail.MaxPage = parseDetailMaxPage(doc, base)
	detail.Replies = parseReplies(doc, base, now)
	return detail, nil
}

var commentIDRe = regexp.MustCompile(`^Comment_(\d+)$`)

// parseReplies 解析本页回复：id=Comment_<id> 容器内的作者/时间/Message 正文。
func parseReplies(doc *html.Node, base *url.URL, now time.Time) []Reply {
	var replies []Reply
	walk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}
		m := commentIDRe.FindStringSubmatch(attr(n, "id"))
		if m == nil {
			return
		}
		reply := Reply{ID: m[1], Author: extractDetailAuthor(n)}
		// 回复直达链接：容器内楼层时间锚点 /discussion/comment/<id>/，
		// 取不到按站点域名拼。活动更新推送用它，点开直接看到该回复，
		// 不用帖子首楼链接（套餐在后面页回复里时首楼看不到）。
		if base != nil && base.Host != "" {
			scheme := base.Scheme
			if scheme == "" {
				scheme = "https"
			}
			reply.URL = scheme + "://" + base.Host +
				"/discussion/comment/" + reply.ID + "/#Comment_" + reply.ID
		}
		var message *html.Node
		walk(n, func(c *html.Node) {
			if c.Type != html.ElementNode {
				return
			}
			if c.Data == "a" && strings.Contains(attr(c, "href"),
				"/discussion/comment/"+reply.ID) {
				if u := resolveURL(base, attr(c, "href")); u != "" {
					reply.URL = u
				}
			}
			if reply.PostedAt.IsZero() && c.Data == "time" {
				reply.PostedAt = extractTimeNode(c, now)
			}
			if message == nil && hasClass(c, "Message") {
				message = c
			}
		})
		if message != nil {
			reply.Text = cleanText(renderText(message, base))
			// 链接从整个回复容器收集，不只 Message：订购按钮/横幅链接
			// 可能在正文 div 之外。签名/引用仍跳过，LET 站内链接排除。
			seen := map[string]bool{}
			var details []Link
			collectLinks(n, base, func(link Link) {
				if link.URL == "" || seen[link.URL] {
					return
				}
				if u, err := url.Parse(link.URL); err == nil &&
					(u.Hostname() == "lowendtalk.com" ||
						strings.HasSuffix(u.Hostname(), ".lowendtalk.com")) {
					return // 站内链接（作者主页/楼层锚点/反应按钮）不是优惠链接
				}
				seen[link.URL] = true
				reply.Links = append(reply.Links, link.URL)
				details = append(details, link)
			})
			reply.OrderLinks = RankOrderLinks(details, reply.Author)
		}
		if reply.Text != "" {
			replies = append(replies, reply)
		}
	})
	return replies
}

func extractDetailAuthor(scope *html.Node) string {
	author := ""
	// a.Username 最准；其次 DiscussionAuthor 内的链接。
	walk(scope, func(n *html.Node) {
		if author == "" && n.Type == html.ElementNode && n.Data == "a" && hasClass(n, "Username") {
			author = strings.TrimSpace(textContent(n))
		}
	})
	if author == "" {
		author = extractAuthor(scope)
	}
	return author
}

// parseEditedTitle 解析 DateUpdated 的 title："Edited December 30, 2026 7:00AM by X"。
func parseEditedTitle(title string) time.Time {
	s := strings.TrimSpace(title)
	s = strings.TrimPrefix(s, "Edited ")
	s = strings.TrimPrefix(s, "edited ")
	if idx := strings.LastIndex(s, " by "); idx > 0 {
		s = s[:idx]
	}
	return parseTimeAttr(strings.TrimSpace(s))
}

// collectLinks 收集正文链接（跳过签名/引用/script 等不计入正文的区域）。
func collectLinks(n *html.Node, base *url.URL, fn func(Link)) {
	if n.Type == html.ElementNode && skipNode(n) {
		return
	}
	if n.Type == html.ElementNode && n.Data == "a" {
		if href := resolveURL(base, attr(n, "href")); href != "" {
			fn(Link{URL: href, Text: strings.TrimSpace(textContent(n))})
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		collectLinks(c, base, fn)
	}
}

// skipNode 判断节点是否不属于正文：script/style、签名、引用块。
// button 不跳过：楼主回复里的订购按钮（<button><a href> 或按钮样式链接）
// 是优惠内容的一部分，链接和文字都要抓。
func skipNode(n *html.Node) bool {
	switch n.Data {
	case "script", "style", "noscript", "iframe", "form":
		return true
	}
	for _, class := range strings.Fields(attr(n, "class")) {
		lower := strings.ToLower(class)
		if strings.Contains(lower, "signature") || class == "UserQuote" {
			return true
		}
	}
	return false
}

// renderText 把正文 DOM 渲染为保留结构的纯文本：
// 表格行 "单元格 | 单元格"，图片 [图片: alt]，链接 "文字 (URL)"。
func renderText(root *html.Node, base *url.URL) string {
	var sb strings.Builder
	var rec func(*html.Node)
	rec = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
			return
		}
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				rec(c)
			}
			return
		}
		if skipNode(n) {
			return
		}
		switch n.Data {
		case "br":
			sb.WriteString("\n")
			return
		case "img":
			if alt := strings.TrimSpace(attr(n, "alt")); alt != "" {
				sb.WriteString("[图片: " + alt + "]")
			} else {
				sb.WriteString("[图片]")
			}
			return
		case "a":
			href := resolveURL(base, attr(n, "href"))
			text := strings.TrimSpace(inlineText(n, base))
			switch {
			case href == "":
				sb.WriteString(text)
			case text == "" || text == href:
				sb.WriteString(href)
			default:
				sb.WriteString(text + " (" + href + ")")
			}
			return
		case "tr":
			var cells []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && (c.Data == "td" || c.Data == "th") {
					cells = append(cells, strings.TrimSpace(inlineText(c, base)))
				}
			}
			if len(cells) > 0 {
				sb.WriteString("\n" + strings.Join(cells, " | ") + "\n")
			}
			return
		case "li":
			sb.WriteString("\n- ")
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				rec(c)
			}
			sb.WriteString("\n")
			return
		}
		if blockTags[n.Data] {
			sb.WriteString("\n")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			rec(c)
		}
		if blockTags[n.Data] {
			sb.WriteString("\n")
		}
	}
	rec(root)
	return sb.String()
}

// inlineText 渲染行内文本（链接/图片同样保留），不产生块级换行。
func inlineText(root *html.Node, base *url.URL) string {
	var sb strings.Builder
	var rec func(*html.Node)
	rec = func(n *html.Node) {
		if n.Type == html.TextNode {
			sb.WriteString(n.Data)
			return
		}
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				rec(c)
			}
			return
		}
		if skipNode(n) {
			return
		}
		switch n.Data {
		case "br":
			sb.WriteString(" ")
			return
		case "img":
			if alt := strings.TrimSpace(attr(n, "alt")); alt != "" {
				sb.WriteString("[图片: " + alt + "]")
			} else {
				sb.WriteString("[图片]")
			}
			return
		case "a":
			href := resolveURL(base, attr(n, "href"))
			text := strings.TrimSpace(textContent(n))
			switch {
			case href == "":
				sb.WriteString(text)
			case text == "" || text == href:
				sb.WriteString(href)
			default:
				sb.WriteString(text + " (" + href + ")")
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			rec(c)
		}
	}
	rec(root)
	return spacesRe.ReplaceAllString(sb.String(), " ")
}

var (
	orderKeywords   = []string{"cart", "order", "buy", "billing", "checkout", "pid=", "add&pid", "aff.php", "aff="}
	socialHosts     = []string{"twitter.com", "x.com", "facebook.com", "instagram.com", "youtube.com", "youtu.be", "discord.gg", "discord.com", "t.me", "telegram.me", "github.com", "reddit.com", "linkedin.com"}
	imageExtensions = []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".bmp"}
)


// nonOrderHosts 是 BGP/ASN 查询、whois、IP 查询类站点：帖子里出现
// 是网络信息佐证，不是订购入口，永远不作购买链接（Cloudnium 的
// bgp.tools/as/25846 被当购买链接探针被拦提醒即此误判）。
var nonOrderHosts = []string{
	"bgp.tools", "bgp.he.net", "peeringdb.com", "whois.com",
	"who.is", "ipinfo.io", "ip-api.com", "whatismyip.com",
	"whatismyipaddress.com", "speedtest.net", "fast.com",
	"downforeveryoneorjustme.com", "isitdownrightnow.com",
}

// nonOrderHostLabels 是子域名标签命中即非订购页：Looking Glass、
// 测速、状态页、whois、BGP 查询。商家订购页不会挂这些子域。
var nonOrderHostLabels = map[string]bool{
	"lg": true, "lookingglass": true, "looking-glass": true,
	"speedtest": true, "status": true,
	"uptime": true, "whois": true, "bgp": true, "asn": true,
	"traceroute": true,
}

var (
	asnPathRe     = regexp.MustCompile(`(?i)/(as|asn)/\d+`)
	nonOrderPathRe = regexp.MustCompile(`(?i)looking[-_ ]?glass|speed[-_ ]?test|/whois|/lg(/|$)|/status(/|$)|network[-_ ]?status`)
	nonOrderTextRe = regexp.MustCompile(`(?i)looking glass|speed ?test|bgp (session|info|lookup)|asn lookup|whois|status page|network status|test ip|ping test`)
)

// IsNonOrderLink 判断链接是否为非订购链接（BGP/ASN 查询、
// Looking Glass、测速/状态页、whois/IP 查询）：不作购买链接、
// 不作配置块锚点。带明确订购信号（cart/checkout/pid=/aff）的
// 链接不排除，避免误伤商家订购页。
func IsNonOrderLink(rawURL, text string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return false
	}
	hay := strings.ToLower(rawURL)
	for _, kw := range []string{"cart.php", "checkout", "pid=", "aff.php", "aff=", "add&pid"} {
		if strings.Contains(hay, kw) {
			return false
		}
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range nonOrderHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	for _, label := range strings.Split(host, ".") {
		if nonOrderHostLabels[label] {
			return true
		}
	}
	if asnPathRe.MatchString(u.Path) || nonOrderPathRe.MatchString(u.Path) {
		return true
	}
	if text != "" && nonOrderTextRe.MatchString(text) {
		return true
	}
	return false
}

// RankOrderLinks 给订购链接候选排序：含 cart/order/buy/billing/checkout/pid=
// 的最优先，商家域名（与作者名相关或带路径的外链）次之；
// 排除 LET 本站、图片直链与社交链接。
func RankOrderLinks(links []Link, author string) []Link {
	type scored struct {
		link  Link
		score int
		idx   int
	}
	var cands []scored
	authorKey := normalizeHostKey(author)
	for i, link := range links {
		u, err := url.Parse(link.URL)
		if err != nil || u.Host == "" {
			continue
		}
		host := strings.ToLower(u.Hostname())
		if host == "lowendtalk.com" || strings.HasSuffix(host, ".lowendtalk.com") {
			continue
		}
		lowerPath := strings.ToLower(u.Path)
		isImage := false
		for _, ext := range imageExtensions {
			if strings.HasSuffix(lowerPath, ext) {
				isImage = true
				break
			}
		}
		if isImage {
			continue
		}
		isSocial := false
		for _, social := range socialHosts {
			if host == social || strings.HasSuffix(host, "."+social) {
				isSocial = true
				break
			}
		}
		if isSocial {
			continue
		}
		if IsNonOrderLink(link.URL, link.Text) {
			continue // BGP/LG/测速/状态/whois 类不是购买链接
		}
		score := 0
		haystack := strings.ToLower(link.URL + " " + link.Text)
		for _, kw := range orderKeywords {
			if strings.Contains(haystack, kw) {
				score += 100
				break
			}
		}
		if authorKey != "" && strings.Contains(normalizeHostKey(host), authorKey) {
			score += 40 // 商家自有域名
		}
		if u.Path != "" && u.Path != "/" {
			score += 10
		}
		if u.RawQuery != "" {
			score += 5
		}
		cands = append(cands, scored{link: link, score: score, idx: i})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].idx < cands[j].idx
	})
	out := make([]Link, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.link)
	}
	return out
}

// normalizeHostKey 去掉非字母数字并转小写，用于作者名与域名比对。
func normalizeHostKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// FilterRecent 只保留最近 days 天内的帖子（按发帖时间，无则最后回复）；
// 时间未知的保留（详情页再校正）。
func FilterRecent(posts []Post, days int, now time.Time) []Post {
	if days <= 0 {
		return posts
	}
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	var out []Post
	for _, p := range posts {
		t := p.EffectiveTime()
		if t.IsZero() || !t.Before(cutoff) {
			out = append(out, p)
		}
	}
	return out
}

// IsStale 判断时间是否超出最近 days 天窗口（零值不算过期）。
func IsStale(t time.Time, days int, now time.Time) bool {
	if t.IsZero() || days <= 0 {
		return false
	}
	return t.Before(now.Add(-time.Duration(days) * 24 * time.Hour))
}

// extractTimeNode 从 time 元素取时间：datetime 属性 -> title 属性 -> 文本（相对时间）。
func extractTimeNode(n *html.Node, now time.Time) time.Time {
	if t := parseTimeAttr(attr(n, "datetime")); !t.IsZero() {
		return t
	}
	if t := parseTimeAttr(attr(n, "title")); !t.IsZero() {
		return t
	}
	text := strings.TrimSpace(textContent(n))
	if t := parseRelativeTime(text, now); !t.IsZero() {
		return t
	}
	return parseTimeAttr(text)
}

var timeLayouts = []string{
	time.RFC3339,
	time.RFC1123Z,
	time.RFC1123,
	time.RFC822Z,
	time.RFC822,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"January 2, 2006 3:04PM",  // LET title 格式：December 30, 2026 7:00AM
	"January 2, 2006 3:04 PM", // 带空格变体
	"January 2, 2006",
	"Jan 2, 2006 3:04PM",
	"2006-01-02",
}

func parseTimeAttr(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	if unix, err := strconv.ParseInt(s, 10, 64); err == nil && unix > 0 {
		return time.Unix(unix, 0).UTC()
	}
	return time.Time{}
}

var relativeRe = regexp.MustCompile(`(?i)^(\d+|an?)\s+(second|minute|hour|day|week|month|year)s?\s+ago$`)

// parseRelativeTime 解析 "3 hours ago" / "a day ago" / "yesterday" / "just now"。
func parseRelativeTime(s string, now time.Time) time.Time {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "just now", "now":
		return now
	case "yesterday":
		return now.Add(-24 * time.Hour)
	}
	m := relativeRe.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}
	}
	n := 1
	if m[1] != "a" && m[1] != "an" {
		n, _ = strconv.Atoi(m[1])
	}
	var unit time.Duration
	switch m[2] {
	case "second":
		unit = time.Second
	case "minute":
		unit = time.Minute
	case "hour":
		unit = time.Hour
	case "day":
		unit = 24 * time.Hour
	case "week":
		unit = 7 * 24 * time.Hour
	case "month":
		unit = 30 * 24 * time.Hour
	case "year":
		unit = 365 * 24 * time.Hour
	}
	return now.Add(-time.Duration(n) * unit)
}

func resolveURL(base *url.URL, href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "javascript:") {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

// --- html 树工具 ---

func walk(n *html.Node, fn func(*html.Node)) {
	fn(n)
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, fn)
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func hasDescendantClass(n *html.Node, class string) bool {
	found := false
	walk(n, func(node *html.Node) {
		if node != n && node.Type == html.ElementNode && hasClass(node, class) {
			found = true
		}
	})
	return found
}

func ancestor(n *html.Node, tag string) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && p.Data == tag {
			return p
		}
	}
	return nil
}

func hasAncestorClass(n *html.Node, class string) bool {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && hasClass(p, class) {
			return true
		}
	}
	return false
}

func textContent(n *html.Node) string {
	var sb strings.Builder
	walk(n, func(node *html.Node) {
		if node.Type == html.TextNode {
			sb.WriteString(node.Data)
		}
	})
	return sb.String()
}

var blockTags = map[string]bool{
	"p": true, "div": true, "li": true, "br": true, "tr": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "blockquote": true, "pre": true,
	"table": true, "ul": true, "ol": true,
}

var multiBlankRe = regexp.MustCompile(`\n{3,}`)
var spacesRe = regexp.MustCompile(`[ \t]+`)

func cleanText(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(spacesRe.ReplaceAllString(line, " "))
	}
	return strings.TrimSpace(multiBlankRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// parseDetailMaxPage 从详情页分页链接取最大页码（/discussion/<id>/.../pN）。
func parseDetailMaxPage(doc *html.Node, base *url.URL) int {
	maxPage := 0
	walk(doc, func(n *html.Node) {
		if n.Type != html.ElementNode || n.Data != "a" {
			return
		}
		href := resolveURL(base, attr(n, "href"))
		u, err := url.Parse(href)
		if err != nil || !strings.Contains(u.Path, "/discussion/") {
			return
		}
		if m := pageRe.FindStringSubmatch(strings.TrimSuffix(u.Path, "/")); m != nil {
			if page, err := strconv.Atoi(m[1]); err == nil && page > maxPage {
				maxPage = page
			}
		}
	})
	return maxPage
}
