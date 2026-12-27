package nodes

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"starline/internal/yamlguard"
)

// ParsedNode holds normalized metadata extracted from a proxy node's raw name
// and optional Mihomo type field.
type ParsedNode struct {
	RawName     string `json:"raw_name"`
	CleanName   string `json:"clean_name"`
	ProviderTag string `json:"provider_tag,omitempty"`
	RegionCode  string `json:"region_code,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Multiplier  string `json:"multiplier,omitempty"`
	IsInfoNode  bool   `json:"is_info_node"`
	IsBuiltin   bool   `json:"is_builtin,omitempty"`
}

// ProfileShape summarizes the structural kind and key metrics of a Mihomo YAML profile.
type ProfileShape struct {
	Kind                string   `json:"kind"` // "curated" | "raw_nodes" | "minimal"
	ProxyCount          int      `json:"proxy_count"`
	UsableProxyCount    int      `json:"usable_proxy_count"`
	InfoNodeCount       int      `json:"info_node_count"`
	GroupCount          int      `json:"group_count"`
	RuleCount           int      `json:"rule_count"`
	RuleProviderCount   int      `json:"rule_provider_count"`
	HasDialerChain      bool     `json:"has_dialer_chain"`
	HasProxyProviders   bool     `json:"has_proxy_providers"`
	Regions             []string `json:"regions"`
	SuggestManagedRules bool     `json:"suggest_managed_rules"`
}

var builtinNames = map[string]struct{}{
	"DIRECT":      {},
	"REJECT":      {},
	"REJECT-DROP": {},
	"PASS":        {},
	"COMPATIBLE":  {},
}

var groupTypeSet = map[string]struct{}{
	"selector":     {},
	"fallback":     {},
	"urltest":      {},
	"url-test":     {},
	"loadbalance":  {},
	"load-balance": {},
	"relay":        {},
}

var euBucketCodes = map[string]struct{}{
	"UK": {}, "DE": {}, "NL": {}, "FR": {}, "IT": {}, "ES": {},
	"CH": {}, "SE": {}, "NO": {}, "FI": {}, "PL": {}, "IE": {}, "EU": {},
}

// ambiguousWordCodes are 2-letter region codes that collide with common lowercase
// English words (e.g. "in", "no", "it", "my", "id"). They only match standalone
// when uppercase or adjacent to a separator/digit.
var ambiguousWordCodes = map[string]struct{}{
	"IN": {}, "NO": {}, "IT": {}, "MY": {}, "ID": {},
}

type regionKeyword struct {
	code     string
	altCodes []string
	terms    []string
}

// regionKeywords maps standard ISO-3166 (plus EU, UK alias for GB) codes to
// generic localized/English keywords. Note: ID appears before IN so "印度尼西亚"
// resolves to ID rather than IN.
var regionKeywords = []regionKeyword{
	{code: "HK", terms: []string{"香港", "hong kong", "hongkong"}},
	{code: "TW", terms: []string{"台湾", "台灣", "taiwan", "taipei", "台北"}},
	{code: "SG", terms: []string{"新加坡", "狮城", "singapore"}},
	{code: "JP", terms: []string{"日本", "东京", "東京", "大阪", "tokyo", "osaka", "japan"}},
	{code: "US", altCodes: []string{"USA"}, terms: []string{"美国", "美國", "united states", "america", "los angeles", "san jose", "seattle", "new york"}},
	{code: "KR", terms: []string{"韩国", "韓國", "首尔", "首爾", "korea", "seoul"}},
	{code: "UK", altCodes: []string{"GB"}, terms: []string{"英国", "英國", "伦敦", "倫敦", "united kingdom", "britain", "london"}},
	{code: "DE", terms: []string{"德国", "德國", "法兰克福", "法蘭克福", "germany", "frankfurt"}},
	{code: "NL", terms: []string{"荷兰", "荷蘭", "阿姆斯特丹", "netherlands", "amsterdam"}},
	{code: "FR", terms: []string{"法国", "法國", "巴黎", "france", "paris"}},
	{code: "CA", terms: []string{"加拿大", "多伦多", "温哥华", "canada", "toronto", "vancouver"}},
	{code: "AU", terms: []string{"澳大利亚", "澳洲", "悉尼", "australia", "sydney"}},
	{code: "EU", terms: []string{"欧洲", "歐洲", "europe"}},
	{code: "RU", terms: []string{"俄罗斯", "俄羅斯", "莫斯科", "russia", "moscow"}},
	{code: "ID", terms: []string{"印度尼西亚", "印度尼西亞", "印尼", "indonesia"}},
	{code: "IN", terms: []string{"印度", "孟买", "india", "mumbai"}},
	{code: "BR", terms: []string{"巴西", "brazil"}},
	{code: "MY", terms: []string{"马来西亚", "馬來西亞", "大马", "malaysia"}},
	{code: "TH", terms: []string{"泰国", "泰國", "曼谷", "thailand", "bangkok"}},
	{code: "VN", terms: []string{"越南", "vietnam"}},
	{code: "PH", terms: []string{"菲律宾", "菲律賓", "philippines"}},
	{code: "TR", terms: []string{"土耳其", "turkey"}},
	{code: "IT", terms: []string{"意大利", "義大利", "italy"}},
	{code: "ES", terms: []string{"西班牙", "spain"}},
	{code: "CH", terms: []string{"瑞士", "switzerland"}},
	{code: "SE", terms: []string{"瑞典", "sweden"}},
	{code: "NO", terms: []string{"挪威", "norway"}},
	{code: "FI", terms: []string{"芬兰", "芬蘭", "finland"}},
	{code: "PL", terms: []string{"波兰", "波蘭", "poland"}},
	{code: "IE", terms: []string{"爱尔兰", "愛爾蘭", "ireland"}},
	{code: "AR", terms: []string{"阿根廷", "argentina"}},
	{code: "MX", terms: []string{"墨西哥", "mexico"}},
	{code: "ZA", terms: []string{"南非", "south africa"}},
	{code: "AE", terms: []string{"阿联酋", "迪拜", "dubai", "uae"}},
	{code: "CN", terms: []string{"中国", "中國", "国内", "國內", "北京", "上海", "广州", "廣州", "深圳", "china", "beijing", "shanghai", "guangzhou", "shenzhen"}},
}

var (
	regionCodeSet = func() map[string]struct{} {
		m := make(map[string]struct{}, len(regionKeywords))
		for _, rk := range regionKeywords {
			m[rk.code] = struct{}{}
		}
		return m
	}()
	regionByCode = func() map[string]regionKeyword {
		m := make(map[string]regionKeyword, len(regionKeywords))
		for _, rk := range regionKeywords {
			m[rk.code] = rk
		}
		return m
	}()
)

type protocolEntry struct {
	pattern *regexp.Regexp
	label   string
}

var protocolMap = []protocolEntry{
	{regexp.MustCompile(`(?i)^hysteria\s*2$|^hy2$`), "HY2"},
	{regexp.MustCompile(`(?i)^hysteria$|^hy$`), "HY"},
	{regexp.MustCompile(`(?i)^any[\s_-]*tls$`), "AnyTLS"},
	{regexp.MustCompile(`(?i)^vmess$`), "VMess"},
	{regexp.MustCompile(`(?i)^vless$`), "VLESS"},
	{regexp.MustCompile(`(?i)^trojan$`), "Trojan"},
	{regexp.MustCompile(`(?i)^shadowsocksr$|^ssr$`), "SSR"},
	{regexp.MustCompile(`(?i)^shadowsocks$|^ss$`), "SS"},
	{regexp.MustCompile(`(?i)^tuic$`), "TUIC"},
	{regexp.MustCompile(`(?i)^wireguard$|^wg$`), "WG"},
	{regexp.MustCompile(`(?i)^snell$`), "Snell"},
	{regexp.MustCompile(`(?i)^naive(?:proxy)?$`), "Naive"},
	{regexp.MustCompile(`(?i)^https?$`), "HTTP"},
	{regexp.MustCompile(`(?i)^socks(?:5|4)?$`), "SOCKS"},
	{regexp.MustCompile(`(?i)^reality$`), "Reality"},
}

var (
	// Ordered longest-first so e.g. hysteria2 matches before hysteria/hy, ssr before ss.
	protocolTokenList = `hysteria2|hy2|hysteria|anytls|vmess|vless|trojan|shadowsocksr|shadowsocks|tuic|wireguard|snell|naiveproxy|naive|reality|https|http|socks5|socks4|socks|ssr|ss|wg|hy`

	protocolSuffixRe = regexp.MustCompile(`(?i)[\s\-_|·/]+(` + protocolTokenList + `)$`)
	protocolAnyRe    = regexp.MustCompile(`(?i)(` + protocolTokenList + `)`)

	pureMultiplierRe = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*[xX×倍]$`)
	multiplierRe     = regexp.MustCompile(`(\d+(?:\.\d+)?)\s*[xX×倍]`)

	emptyBracketsRe = regexp.MustCompile(`\[\s*\]|\(\s*\)|【\s*】`)
	multiSpaceRe    = regexp.MustCompile(`\s{2,}`)
	multiSepRe      = regexp.MustCompile(`[\-_|·/:：]{2,}`)
	urlRe           = regexp.MustCompile(`(?i)https?://\S+`)

	expiryDateRe   = regexp.MustCompile(`20\d{2}[-/]\d{2}[-/]\d{2}`)
	trafficQuotaRe = regexp.MustCompile(`\d+(?:\.\d+)?\s*(?:[kmgtp]i?b?\b|字节|%)`)
)

var infoASCIIKeywords = []string{
	"expire", "remaining", "reset", "renew", "website",
}

var infoCJKKeywords = []string{
	"剩余", "到期", "官网", "重置", "套餐", "续费", "订阅",
	"失联", "公告", "通知", "网址", "客服", "群组", "过期", "距离下次",
}

var expiryStatusASCIIWords = []string{
	"exp", "valid", "until", "due", "till", "date", "period",
	"plan", "cycle", "quota", "bandwidth", "left", "day", "days",
	"update", "updated", "next",
}

var expiryStatusCJKTerms = []string{
	"截止", "有效", "下次", "更新", "天", "日",
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func isASCIIDigit(r rune) bool {
	return r >= '0' && r <= '9'
}

func isSeparatorRune(r rune) bool {
	switch r {
	case '-', '_', '|', '·', '/', ':', '：', '•', '>', '›', '»':
		return true
	default:
		return unicode.IsSpace(r)
	}
}

func isBracketRune(r rune) bool {
	switch r {
	case '(', ')', '[', ']', '【', '】':
		return true
	default:
		return false
	}
}

func isCJK(r rune) bool {
	return unicode.Is(unicode.Han, r)
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

func isDecorativeRune(r rune) bool {
	if isRegionalIndicator(r) {
		return true
	}
	if r == 0x200D || r == 0xFE0F || r == 0xFE0E || r == 0x20E3 {
		return true
	}
	switch {
	case r >= 0x2300 && r <= 0x23FF:
		return true
	case r >= 0x25AA && r <= 0x25FE:
		return true
	case r >= 0x2600 && r <= 0x27BF:
		return true
	case r >= 0x2934 && r <= 0x2935:
		return true
	case r >= 0x2B05 && r <= 0x2B07:
		return true
	case r >= 0x2B1B && r <= 0x2B1C:
		return true
	case r >= 0x2B50 && r <= 0x2B55:
		return true
	case r == 0x3030 || r == 0x303D || r == 0x3297 || r == 0x3299:
		return true
	case r >= 0x1F000 && r <= 0x1FAFF:
		return true
	default:
		return false
	}
}

func extractFirstFlagRegion(s string) string {
	runes := []rune(s)
	for i := 0; i+1 < len(runes); i++ {
		if isRegionalIndicator(runes[i]) && isRegionalIndicator(runes[i+1]) {
			a := byte('A' + (runes[i] - 0x1F1E6))
			b := byte('A' + (runes[i+1] - 0x1F1E6))
			code := string([]byte{a, b})
			if code == "GB" {
				return "UK"
			}
			return code
		}
	}
	return ""
}

func stripDecorative(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	leading := true
	for _, r := range s {
		if isDecorativeRune(r) {
			if !leading {
				b.WriteByte(' ')
			}
			continue
		}
		if leading && isSeparatorRune(r) {
			continue
		}
		leading = false
		b.WriteRune(r)
	}
	return b.String()
}

func cleanupEdges(s string) string {
	s = emptyBracketsRe.ReplaceAllString(s, " ")
	s = multiSpaceRe.ReplaceAllString(s, " ")
	s = multiSepRe.ReplaceAllStringFunc(s, func(match string) string {
		if strings.ContainsRune(match, '-') {
			return "-"
		}
		return " "
	})
	return strings.TrimFunc(s, func(r rune) bool {
		return isSeparatorRune(r)
	})
}

func normalizeProtocol(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if _, isGroup := groupTypeSet[strings.ToLower(trimmed)]; isGroup {
		return ""
	}
	if _, isBuiltin := builtinNames[strings.ToUpper(trimmed)]; isBuiltin {
		return ""
	}
	for _, entry := range protocolMap {
		if entry.pattern.MatchString(trimmed) {
			return entry.label
		}
	}
	return ""
}

func normalizeMultiplier(text string) string {
	m := pureMultiplierRe.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return ""
	}
	return m[1] + "x"
}

func normalizeRegionCode(text string) string {
	up := strings.ToUpper(strings.TrimSpace(text))
	switch up {
	case "GB":
		return "UK"
	case "USA":
		return "US"
	}
	if _, ok := regionCodeSet[up]; ok {
		return up
	}
	return ""
}

func extractLeadingBracket(s string) (inner, rest string, ok bool) {
	trimmed := strings.TrimLeftFunc(s, unicode.IsSpace)
	if trimmed == "" {
		return "", s, false
	}
	openR, size := utf8.DecodeRuneInString(trimmed)
	var closeR rune
	switch openR {
	case '[':
		closeR = ']'
	case '【':
		closeR = '】'
	default:
		return "", s, false
	}
	afterOpen := trimmed[size:]
	closeIdx := strings.IndexRune(afterOpen, closeR)
	if closeIdx <= 0 {
		return "", s, false
	}
	inner = strings.TrimSpace(afterOpen[:closeIdx])
	if inner == "" || utf8.RuneCountInString(inner) > 20 {
		return "", s, false
	}
	rest = afterOpen[closeIdx+utf8.RuneLen(closeR):]
	return inner, rest, true
}

func extractTrailingBracket(s string) (inner, rest string, ok bool) {
	trimmed := strings.TrimRightFunc(s, unicode.IsSpace)
	if trimmed == "" {
		return "", s, false
	}
	closeR, size := utf8.DecodeLastRuneInString(trimmed)
	var openR rune
	switch closeR {
	case ']':
		openR = '['
	case '】':
		openR = '【'
	default:
		return "", s, false
	}
	beforeClose := trimmed[:len(trimmed)-size]
	openIdx := strings.LastIndex(beforeClose, string(openR))
	if openIdx < 0 {
		return "", s, false
	}
	inner = strings.TrimSpace(beforeClose[openIdx+utf8.RuneLen(openR):])
	if inner == "" || utf8.RuneCountInString(inner) > 20 {
		return "", s, false
	}
	rest = beforeClose[:openIdx]
	return inner, rest, true
}

func isMultiplierBoundaryBefore(r rune, atStart bool) bool {
	return atStart || isSeparatorRune(r) || isBracketRune(r) || isCJK(r)
}

func isMultiplierBoundaryAfter(r rune, atEnd bool) bool {
	return atEnd || isSeparatorRune(r) || isBracketRune(r) || isCJK(r)
}

func extractMultiplier(s string) (mult, cleaned string) {
	locs := multiplierRe.FindAllStringSubmatchIndex(s, -1)
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		var prev, next rune
		atStart := start == 0
		if !atStart {
			prev, _ = utf8.DecodeLastRuneInString(s[:start])
		}
		atEnd := end == len(s)
		if !atEnd {
			next, _ = utf8.DecodeRuneInString(s[end:])
		}
		if !isMultiplierBoundaryBefore(prev, atStart) || !isMultiplierBoundaryAfter(next, atEnd) {
			continue
		}
		mult = s[loc[2]:loc[3]] + "x"
		candidate := cleanupEdges(s[:start] + " " + s[end:])
		if candidate != "" {
			return mult, candidate
		}
		return mult, s
	}
	return "", s
}

func findProtocolInName(s string) string {
	// Strip URLs before scanning so "https://example.com" isn't mistaken for an HTTP proxy.
	scan := urlRe.ReplaceAllString(s, " ")
	locs := protocolAnyRe.FindAllStringSubmatchIndex(scan, -1)
	for _, loc := range locs {
		start, end := loc[0], loc[1]
		if start > 0 {
			prev, _ := utf8.DecodeLastRuneInString(scan[:start])
			if isASCIILetter(prev) {
				continue
			}
		}
		if end < len(scan) {
			next, _ := utf8.DecodeRuneInString(scan[end:])
			if isASCIILetter(next) {
				continue
			}
			tok := strings.ToLower(scan[loc[2]:loc[3]])
			if (tok == "http" || tok == "https") && next == ':' {
				continue
			}
		}
		if proto := normalizeProtocol(scan[loc[2]:loc[3]]); proto != "" {
			return proto
		}
	}
	return ""
}

func containsASCIIWordStart(lower, kw string) bool {
	offset := 0
	for {
		idx := strings.Index(lower[offset:], kw)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		if pos == 0 {
			return true
		}
		prev, _ := utf8.DecodeLastRuneInString(lower[:pos])
		if !isASCIILetter(prev) {
			return true
		}
		offset = pos + len(kw)
	}
}

func containsASCIIWholeWord(lower, kw string) bool {
	offset := 0
	for {
		idx := strings.Index(lower[offset:], kw)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		end := pos + len(kw)
		okBefore := pos == 0
		if !okBefore {
			prev, _ := utf8.DecodeLastRuneInString(lower[:pos])
			okBefore = !isASCIILetter(prev)
		}
		okAfter := end == len(lower)
		if !okAfter {
			next, _ := utf8.DecodeRuneInString(lower[end:])
			okAfter = !isASCIILetter(next)
		}
		if okBefore && okAfter {
			return true
		}
		offset = pos + len(kw)
	}
}

func detectInfoNode(rawName string) bool {
	lower := strings.ToLower(rawName)
	if (strings.Contains(lower, "流量") || containsASCIIWholeWord(lower, "traffic")) && trafficQuotaRe.MatchString(lower) {
		return true
	}
	for _, kw := range infoCJKKeywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	for _, kw := range infoASCIIKeywords {
		if containsASCIIWordStart(lower, kw) {
			return true
		}
	}
	if expiryDateRe.MatchString(lower) {
		for _, kw := range expiryStatusCJKTerms {
			if strings.Contains(lower, kw) {
				return true
			}
		}
		for _, kw := range expiryStatusASCIIWords {
			if containsASCIIWholeWord(lower, kw) {
				return true
			}
		}
	}
	return false
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'a' && ca <= 'z' {
			ca -= 'a' - 'A'
		}
		if cb >= 'a' && cb <= 'z' {
			cb -= 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func matchStandaloneCode(s, code string) bool {
	upperCode := strings.ToUpper(code)
	codeLen := len(upperCode)
	if codeLen == 0 {
		return false
	}
	_, ambiguous := ambiguousWordCodes[upperCode]
	for i := 0; i+codeLen <= len(s); {
		if equalFoldASCII(s[i:i+codeLen], upperCode) {
			pos := i
			end := i + codeLen

			var prev, next rune
			hasPrev := pos > 0
			if hasPrev {
				prev, _ = utf8.DecodeLastRuneInString(s[:pos])
			}
			hasNext := end < len(s)
			if hasNext {
				next, _ = utf8.DecodeRuneInString(s[end:])
			}

			// Require non-ASCII-letter boundaries on both sides.
			if (!hasPrev || !isASCIILetter(prev)) && (!hasNext || !isASCIILetter(next)) {
				if !ambiguous {
					return true
				}
				// Guard ambiguous English words ("in", "no", "it", "my", "id"):
				// match only when uppercase in original string or adjacent to a non-space separator/digit.
				if s[pos:end] == upperCode {
					return true
				}
				if (hasPrev && (isASCIIDigit(prev) || (isSeparatorRune(prev) && !unicode.IsSpace(prev)))) ||
					(hasNext && (isASCIIDigit(next) || (isSeparatorRune(next) && !unicode.IsSpace(next)))) {
					return true
				}
			}
		}

		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return false
}

func dedupRegionCode(s, code string) string {
	upperCode := strings.ToUpper(code)
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	changed := false
	for i < len(s) {
		if i+len(upperCode) <= len(s) && strings.EqualFold(s[i:i+len(upperCode)], upperCode) {
			hasPrev := i > 0
			hasNext := i+len(upperCode) < len(s)
			var prev, next rune
			if hasPrev {
				prev, _ = utf8.DecodeLastRuneInString(s[:i])
			}
			if hasNext {
				next, _ = utf8.DecodeRuneInString(s[i+len(upperCode):])
			}
			okBefore := !hasPrev || isSeparatorRune(prev) || isCJK(prev)
			okAfter := !hasNext || isSeparatorRune(next) || isCJK(next) || isASCIIDigit(next)
			if okBefore && okAfter && (!hasPrev || !isASCIILetter(prev)) && (!hasNext || !isASCIILetter(next)) {
				// Avoid leaving dangling spaces before a non-space separator (e.g. "香港 HK-01" -> "香港-01").
				if hasPrev && unicode.IsSpace(prev) && hasNext && isSeparatorRune(next) && !unicode.IsSpace(next) {
					trimmed := strings.TrimRightFunc(out.String(), unicode.IsSpace)
					out.Reset()
					out.WriteString(trimmed)
				}
				i += len(upperCode)
				changed = true
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		out.WriteRune(r)
		i += size
	}
	if !changed {
		return s
	}
	if candidate := cleanupEdges(out.String()); candidate != "" {
		return candidate
	}
	return s
}

func dedupRegionCodes(s string, rk regionKeyword) string {
	s = dedupRegionCode(s, rk.code)
	for _, alt := range rk.altCodes {
		s = dedupRegionCode(s, alt)
	}
	return s
}

// ParseNodeLabel parses a proxy node's raw name and optional type string into
// normalized display and classification metadata using purely generic heuristics.
func ParseNodeLabel(rawName, rawType string) ParsedNode {
	trimmed := strings.TrimSpace(rawName)
	if trimmed == "" {
		return ParsedNode{RawName: rawName, CleanName: ""}
	}

	upperRaw := strings.ToUpper(trimmed)
	if _, ok := builtinNames[upperRaw]; ok {
		return ParsedNode{
			RawName:   rawName,
			CleanName: upperRaw,
			IsBuiltin: true,
		}
	}

	parsed := ParsedNode{
		RawName:    rawName,
		Protocol:   normalizeProtocol(rawType),
		IsInfoNode: detectInfoNode(trimmed),
	}

	// 1. Extract flag emoji region code before stripping decorative emojis.
	parsed.RegionCode = extractFirstFlagRegion(trimmed)

	// Keep a URL-stripped copy for inline protocol detection because cleanupEdges collapses "://".
	urlStripped := urlRe.ReplaceAllString(trimmed, " ")

	// 2. Strip decorative emojis and leading/trailing separators.
	working := cleanupEdges(stripDecorative(trimmed))

	// 3. Extract up to 2 leading bracket tags (`[tag]` / `【tag】`).
	for i := 0; i < 2; i++ {
		inner, rest, ok := extractLeadingBracket(working)
		if !ok {
			break
		}
		if mult := normalizeMultiplier(inner); mult != "" {
			if parsed.Multiplier == "" {
				parsed.Multiplier = mult
			}
			working = rest
			continue
		}
		if proto := normalizeProtocol(inner); proto != "" {
			if parsed.Protocol == "" {
				parsed.Protocol = proto
			}
			working = rest
			continue
		}
		if reg := normalizeRegionCode(inner); reg != "" {
			if parsed.RegionCode == "" {
				parsed.RegionCode = reg
			}
			working = rest
			continue
		}
		if parsed.ProviderTag == "" {
			parsed.ProviderTag = inner
			working = rest
			continue
		}
		break
	}

	// Check an optional trailing bracket tag (e.g. `HK-01 [0.5x]` or `Node 【Tag】`).
	if inner, rest, ok := extractTrailingBracket(working); ok {
		if mult := normalizeMultiplier(inner); mult != "" {
			if parsed.Multiplier == "" {
				parsed.Multiplier = mult
			}
			working = rest
		} else if proto := normalizeProtocol(inner); proto != "" {
			if parsed.Protocol == "" {
				parsed.Protocol = proto
			}
			working = rest
		} else if reg := normalizeRegionCode(inner); reg != "" {
			if parsed.RegionCode == "" {
				parsed.RegionCode = reg
			}
			working = rest
		} else if parsed.ProviderTag == "" {
			parsed.ProviderTag = inner
			working = rest
		}
	}

	working = cleanupEdges(working)

	// 4. Extract generic multiplier like `0.1x`, `0.5x`, `2x`, `4x`, `2倍`.
	if parsed.Multiplier == "" {
		mult, cleaned := extractMultiplier(working)
		if mult != "" {
			parsed.Multiplier = mult
			working = cleaned
		}
	}

	// 5. Extract and strip trailing protocol suffix, then fall back to inline token scan.
	if loc := protocolSuffixRe.FindStringSubmatchIndex(working); loc != nil {
		if proto := normalizeProtocol(working[loc[2]:loc[3]]); proto != "" {
			if parsed.Protocol == "" {
				parsed.Protocol = proto
			}
			if stripped := cleanupEdges(working[:loc[0]]); stripped != "" {
				working = stripped
			}
		}
	}
	if parsed.Protocol == "" {
		if strings.Contains(trimmed, "://") {
			parsed.Protocol = findProtocolInName(urlStripped)
		} else {
			parsed.Protocol = findProtocolInName(working)
		}
	}

	// 6. Detect region from localized/English keyword, or standalone ISO code.
	lowerWorking := strings.ToLower(working)
	for _, rk := range regionKeywords {
		matched := false
		for _, term := range rk.terms {
			if strings.Contains(lowerWorking, term) {
				matched = true
				break
			}
		}
		if matched {
			if parsed.RegionCode == "" {
				parsed.RegionCode = rk.code
			}
			working = dedupRegionCodes(working, rk)
			break
		}
	}

	if parsed.RegionCode == "" {
		for _, rk := range regionKeywords {
			if matchStandaloneCode(working, rk.code) {
				parsed.RegionCode = rk.code
				break
			}
			matchedAlt := false
			for _, alt := range rk.altCodes {
				if matchStandaloneCode(working, alt) {
					parsed.RegionCode = rk.code
					matchedAlt = true
					break
				}
			}
			if matchedAlt {
				break
			}
		}
	}

	// If a flag-derived region code matches a localized/English term in working, deduplicate it.
	if parsed.RegionCode != "" {
		if rk, ok := regionByCode[parsed.RegionCode]; ok {
			lowNow := strings.ToLower(working)
			for _, term := range rk.terms {
				if strings.Contains(lowNow, term) {
					working = dedupRegionCodes(working, rk)
					break
				}
			}
		}
	}

	cleanName := cleanupEdges(working)
	if cleanName == "" {
		cleanName = trimmed
	}
	parsed.CleanName = cleanName
	return parsed
}

// RegionBucket groups fine-grained ISO region codes into high-level routing buckets.
func RegionBucket(regionCode string) string {
	code := strings.ToUpper(strings.TrimSpace(regionCode))
	switch code {
	case "HK", "TW", "SG", "JP", "US", "KR":
		return code
	}
	if _, ok := euBucketCodes[code]; ok {
		return "EU"
	}
	return "OTHER"
}

func hasNonEmptyDialerProxy(m map[string]any) bool {
	if m == nil {
		return false
	}
	raw, ok := m["dialer-proxy"]
	if !ok {
		return false
	}
	s, ok := raw.(string)
	return ok && strings.TrimSpace(s) != ""
}

// InspectProfileYAML safely parses a Mihomo YAML configuration and classifies
// its structural shape without panicking on empty or malformed input.
func InspectProfileYAML(yamlBytes []byte) ProfileShape {
	shape := ProfileShape{
		Kind:    "minimal",
		Regions: []string{},
	}
	if len(strings.TrimSpace(string(yamlBytes))) == 0 {
		return shape
	}

	var doc map[string]any
	if err := yamlguard.UnmarshalSafe(yamlBytes, &doc, yamlguard.Options{}); err != nil || doc == nil {
		return shape
	}

	regionSet := make(map[string]struct{})
	if rawProxies, ok := doc["proxies"].([]any); ok {
		for _, item := range rawProxies {
			p, ok := item.(map[string]any)
			if !ok {
				continue
			}
			shape.ProxyCount++
			if hasNonEmptyDialerProxy(p) {
				shape.HasDialerChain = true
			}
			name, _ := p["name"].(string)
			ptype, _ := p["type"].(string)
			parsed := ParseNodeLabel(name, ptype)
			if parsed.IsInfoNode {
				shape.InfoNodeCount++
				continue
			}
			if parsed.IsBuiltin {
				continue
			}
			shape.UsableProxyCount++
			if parsed.RegionCode != "" {
				regionSet[parsed.RegionCode] = struct{}{}
			}
		}
	}

	if rawGroups, ok := doc["proxy-groups"].([]any); ok {
		shape.GroupCount = len(rawGroups)
		for _, item := range rawGroups {
			if g, ok := item.(map[string]any); ok && hasNonEmptyDialerProxy(g) {
				shape.HasDialerChain = true
			}
		}
	}

	if rawRules, ok := doc["rules"].([]any); ok {
		shape.RuleCount = len(rawRules)
	}

	if rawRuleProviders, ok := doc["rule-providers"].(map[string]any); ok {
		shape.RuleProviderCount = len(rawRuleProviders)
	}

	if rawProxyProviders, ok := doc["proxy-providers"].(map[string]any); ok && len(rawProxyProviders) > 0 {
		shape.HasProxyProviders = true
	}

	if len(regionSet) > 0 {
		regions := make([]string, 0, len(regionSet))
		for r := range regionSet {
			regions = append(regions, r)
		}
		sort.Strings(regions)
		shape.Regions = regions
	}

	switch {
	case shape.HasDialerChain || shape.HasProxyProviders || shape.GroupCount >= 4 || shape.RuleProviderCount >= 2:
		shape.Kind = "curated"
		shape.SuggestManagedRules = false
	case shape.UsableProxyCount >= 3:
		shape.Kind = "raw_nodes"
		shape.SuggestManagedRules = true
	default:
		shape.Kind = "minimal"
		shape.SuggestManagedRules = shape.UsableProxyCount >= 1 && shape.RuleCount < 20
	}

	return shape
}
