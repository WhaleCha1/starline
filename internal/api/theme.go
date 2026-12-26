package api

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"starline/internal/redact"
)

const (
	maxCustomCSSBytes     = 256 << 10 // 256 KiB
	maxThemeAssetBytes    = 4 << 20   // 4 MiB
	maxThemeAssetJSONBody = 6 << 20   // base64 overhead envelope for 4 MiB asset
	maxThemeAssetFormBody = maxThemeAssetBytes + (256 << 10)
	maxAssetStemLen       = 96
	maxSVGDepth           = 64
	maxSVGElements        = 20000
	maxSVGStyleBytes      = 64 << 10
	svgSandboxCSP         = "default-src 'none'; style-src 'unsafe-inline'; sandbox"
)

var (
	themeAssetAllowedExt = map[string]string{
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".webp": "image/webp",
		".svg":  "image/svg+xml",
	}

	reSafeAssetName     = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	reCSSHexEscape      = regexp.MustCompile(`\\([0-9a-fA-F]{1,6})[ \t\r\n\f]?`)
	reCSSImportStmt     = regexp.MustCompile(`(?is)@import\b[^;]*`)
	reCSSURLFunc        = regexp.MustCompile(`(?is)url\s*\(\s*(?:"([^"]*)"|'([^']*)'|([^)]*))\)`)
	reCSSExternalTarget = regexp.MustCompile(`(?i)(?:https?:|//|javascript:|vbscript:|data:|file:|ftp:)`)
	reCSSImageSetStart  = regexp.MustCompile(`(?i)(?:-webkit-)?image-set\s*\(`)
	reCSSDangerPatterns = []struct {
		re     *regexp.Regexp
		reason string
	}{
		{regexp.MustCompile(`(?i)javascript\s*:`), "javascript: URL is not allowed in custom CSS"},
		{regexp.MustCompile(`(?i)vbscript\s*:`), "vbscript: URL is not allowed in custom CSS"},
		{regexp.MustCompile(`(?i)expression\s*\(`), "expression() is not allowed in custom CSS"},
		{regexp.MustCompile(`(?i)behavior\s*:`), "behavior: is not allowed in custom CSS"},
		{regexp.MustCompile(`(?i)-moz-binding`), "-moz-binding is not allowed in custom CSS"},
		{regexp.MustCompile(`(?i)<\s*script`), "<script tag is not allowed in custom CSS"},
		{regexp.MustCompile(`(?i)<\s*/\s*style`), "</style tag is not allowed in custom CSS"},
		{regexp.MustCompile(`(?i)data\s*:\s*(?:text/html|image/svg\+xml)`), "unsafe data: URI is not allowed in custom CSS"},
	}

	reSVGRawForbidden = regexp.MustCompile(`(?i)<!\s*(?:doctype|entity|\[cdata\[)`)
	reSVGForbiddenURL = regexp.MustCompile(`(?i)(?:javascript|vbscript|data\s*:\s*text/html|data\s*:\s*image/svg\+xml)`)

	allowedSVGElements = map[string]struct{}{
		"svg": {}, "g": {}, "path": {}, "circle": {}, "ellipse": {}, "rect": {},
		"line": {}, "polyline": {}, "polygon": {}, "defs": {},
		"lineargradient": {}, "radialgradient": {}, "stop": {},
		"clippath": {}, "mask": {}, "pattern": {}, "filter": {},
		"fegaussianblur": {}, "feoffset": {}, "feblend": {}, "fecolormatrix": {},
		"fecomponenttransfer": {}, "fefuncr": {}, "fefuncg": {}, "fefuncb": {}, "fefunca": {},
		"fecomposite": {}, "feflood": {}, "femerge": {}, "femergenode": {}, "fedropshadow": {},
		"title": {}, "desc": {}, "metadata": {}, "text": {}, "tspan": {},
		"marker": {}, "symbol": {}, "view": {}, "style": {},
	}
)

// ThemeAssetDTO describes a stored local theme asset.
type ThemeAssetDTO struct {
	Name        string `json:"name"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	URL         string `json:"url"`
}

// ThemeStatusResponse reports custom CSS and asset inventory under dataDir/themes.
type ThemeStatusResponse struct {
	Dir            string          `json:"dir"`
	HasCustomCSS   bool            `json:"has_custom_css"`
	CustomCSSBytes int64           `json:"custom_css_bytes"`
	Assets         []ThemeAssetDTO `json:"assets"`
}

type putCustomCSSRequest struct {
	CSS string `json:"css"`
}

type uploadThemeAssetJSONRequest struct {
	Name       string `json:"name"`
	DataBase64 string `json:"data_base64"`
}

func (s *Server) themesDir() string {
	if strings.TrimSpace(s.dataDir) == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "themes")
}

func (s *Server) customCSSPath() string {
	dir := s.themesDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "custom.css")
}

func (s *Server) themeAssetsDir() string {
	dir := s.themesDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "assets")
}

func stripCSSComments(src, replacement string) string {
	var b strings.Builder
	b.Grow(len(src))
	i := 0
	for i < len(src) {
		if i+1 < len(src) && src[i] == '/' && src[i+1] == '*' {
			i += 2
			closed := false
			for i < len(src) {
				if i+1 < len(src) && src[i] == '*' && src[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			b.WriteString(replacement)
			if !closed {
				break
			}
			continue
		}
		b.WriteByte(src[i])
		i++
	}
	return b.String()
}

func unescapeCSSForScan(src string) string {
	// Remove backslash-newline line continuations.
	s := strings.ReplaceAll(src, "\\\r\n", "")
	s = strings.ReplaceAll(s, "\\\n", "")
	s = strings.ReplaceAll(s, "\\\r", "")
	// Decode CSS hex escapes (\6a, \00006a ).
	s = reCSSHexEscape.ReplaceAllStringFunc(s, func(m string) string {
		hexPart := strings.TrimRight(m[1:], " \t\r\n\f")
		v, err := strconv.ParseUint(hexPart, 16, 32)
		if err != nil || v == 0 || v > utf8.MaxRune {
			return " "
		}
		return string(rune(v))
	})
	// Decode remaining single-character backslash escapes (\s -> s).
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isAllowedCSSURL(raw string) bool {
	t := strings.TrimSpace(raw)
	if t == "" {
		return true
	}
	if strings.HasPrefix(t, "#") {
		return !strings.ContainsAny(t, "\r\n\x00")
	}
	if strings.HasPrefix(t, "/api/theme/assets/") {
		return !strings.Contains(t, "..") && !strings.Contains(t, `\`) && !hasControlChar(t) && !reCSSExternalTarget.MatchString(t)
	}
	return false
}

func extractImageSetBodies(css string) ([]string, error) {
	var bodies []string
	searchFrom := 0
	for searchFrom < len(css) {
		loc := reCSSImageSetStart.FindStringIndex(css[searchFrom:])
		if loc == nil {
			break
		}
		openIdx := searchFrom + loc[1] - 1
		depth := 0
		var quote byte
		escaped := false
		closeIdx := -1
		for i := openIdx; i < len(css); i++ {
			ch := css[i]
			if escaped {
				escaped = false
				continue
			}
			if quote != 0 {
				if ch == '\\' {
					escaped = true
				} else if ch == quote {
					quote = 0
				}
				continue
			}
			if ch == '"' || ch == '\'' {
				quote = ch
				continue
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
				if depth == 0 {
					closeIdx = i
					break
				}
			}
		}
		if closeIdx < 0 {
			return nil, errors.New("unclosed image-set() in custom CSS")
		}
		bodies = append(bodies, css[openIdx+1:closeIdx])
		searchFrom = closeIdx + 1
	}
	return bodies, nil
}

func splitTopLevelCSV(s string) []string {
	var out []string
	start := 0
	depth := 0
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' {
				escaped = true
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '(' {
			depth++
		} else if ch == ')' && depth > 0 {
			depth--
		} else if ch == ',' && depth == 0 {
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	out = append(out, strings.TrimSpace(s[start:]))
	return out
}

func validateImageSetBody(body string) error {
	for _, item := range splitTopLevelCSV(body) {
		if item == "" {
			continue
		}
		lower := strings.ToLower(item)
		if strings.HasPrefix(lower, "url(") || strings.HasPrefix(lower, "url ") || strings.HasPrefix(lower, "url\t") {
			if m := reCSSURLFunc.FindStringSubmatch(item); m != nil {
				target := m[1]
				if target == "" {
					target = m[2]
				}
				if target == "" {
					target = m[3]
				}
				if !isAllowedCSSURL(target) {
					return errors.New("external or non-asset image-set() URL is not allowed in custom CSS")
				}
				continue
			}
			return errors.New("malformed url() in image-set() is not allowed in custom CSS")
		}
		if item[0] == '"' || item[0] == '\'' {
			q := item[0]
			end := -1
			escaped := false
			for i := 1; i < len(item); i++ {
				if escaped {
					escaped = false
					continue
				}
				if item[i] == '\\' {
					escaped = true
					continue
				}
				if item[i] == q {
					end = i
					break
				}
			}
			if end < 0 {
				return errors.New("unclosed string in image-set() is not allowed in custom CSS")
			}
			cand := item[1:end]
			if !isAllowedCSSURL(cand) {
				return errors.New("external or non-asset image-set() URL is not allowed in custom CSS")
			}
			continue
		}
		tok := item
		if idx := strings.IndexAny(item, " \t\r\n"); idx >= 0 {
			tok = item[:idx]
		}
		if !isAllowedCSSURL(tok) {
			return errors.New("external or non-asset image-set() URL is not allowed in custom CSS")
		}
	}
	return nil
}

func validateCustomCSS(css string) error {
	if len(css) > maxCustomCSSBytes {
		return errors.New("custom CSS exceeds 256 KiB limit")
	}
	if strings.ContainsRune(css, 0) {
		return errors.New("custom CSS must not contain null bytes")
	}
	if !utf8.ValidString(css) {
		return errors.New("custom CSS must be valid UTF-8")
	}

	noCommentsEmpty := stripCSSComments(css, "")
	noCommentsSpace := stripCSSComments(css, " ")
	views := []string{
		css,
		noCommentsEmpty,
		noCommentsSpace,
		unescapeCSSForScan(noCommentsEmpty),
		unescapeCSSForScan(noCommentsSpace),
	}

	for _, v := range views {
		for _, p := range reCSSDangerPatterns {
			if p.re.MatchString(v) {
				return errors.New(p.reason)
			}
		}
	}

	// Check @import, url(), and image-set() on comment-stripped & unescaped views to block
	// obfuscated external resource loads/exfiltration while allowing harmless text in comments.
	for _, v := range views[1:] {
		for _, stmt := range reCSSImportStmt.FindAllString(v, -1) {
			if reCSSExternalTarget.MatchString(stmt) {
				return errors.New("external @import URL is not allowed in custom CSS")
			}
		}
		for _, m := range reCSSURLFunc.FindAllStringSubmatch(v, -1) {
			target := m[1]
			if target == "" {
				target = m[2]
			}
			if target == "" {
				target = m[3]
			}
			if !isAllowedCSSURL(target) {
				return errors.New("external or non-asset url() is not allowed in custom CSS; only /api/theme/assets/... and #fragments are permitted")
			}
		}
		bodies, err := extractImageSetBodies(v)
		if err != nil {
			return err
		}
		for _, body := range bodies {
			if err := validateImageSetBody(body); err != nil {
				return err
			}
		}
	}
	return nil
}

func isWindowsReservedName(name string) bool {
	base := strings.ToUpper(name)
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func hasControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func validateAssetBasename(name string) (ext string, contentType string, err error) {
	if name == "" {
		return "", "", errors.New("asset name is required")
	}
	if hasControlChar(name) || strings.Contains(name, "/") || strings.Contains(name, `\`) || strings.Contains(name, "..") {
		return "", "", errors.New("invalid asset name: path separators and '..' are forbidden")
	}
	if strings.HasPrefix(name, ".") {
		return "", "", errors.New("invalid asset name: hidden dotfiles are forbidden")
	}
	if filepath.Base(name) != name {
		return "", "", errors.New("invalid asset name: must be a plain basename")
	}
	if !reSafeAssetName.MatchString(name) {
		return "", "", errors.New("invalid asset name: only [a-zA-Z0-9._-] characters are allowed")
	}
	if isWindowsReservedName(name) {
		return "", "", errors.New("invalid asset name: reserved device name")
	}
	ext = strings.ToLower(filepath.Ext(name))
	ct, ok := themeAssetAllowedExt[ext]
	if !ok {
		return "", "", fmt.Errorf("unsupported asset extension %q (allowed: .png, .jpg, .jpeg, .webp, .svg)", ext)
	}
	return ext, ct, nil
}

func sanitizeAssetFilename(raw string) (safeName, ext, contentType string, err error) {
	if raw == "" {
		return "", "", "", errors.New("asset filename is required")
	}
	if hasControlChar(raw) || strings.Contains(raw, "/") || strings.Contains(raw, `\`) || strings.Contains(raw, "..") {
		return "", "", "", errors.New("invalid asset filename: path traversal characters are forbidden")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, ".") {
		return "", "", "", errors.New("invalid asset filename: hidden dotfiles are forbidden")
	}
	if isWindowsReservedName(trimmed) {
		return "", "", "", errors.New("invalid asset filename: reserved device name")
	}
	ext = strings.ToLower(filepath.Ext(trimmed))
	ct, ok := themeAssetAllowedExt[ext]
	if !ok {
		return "", "", "", fmt.Errorf("unsupported asset extension %q (allowed: .png, .jpg, .jpeg, .webp, .svg)", ext)
	}
	stemRaw := strings.TrimSuffix(trimmed, filepath.Ext(trimmed))
	var b strings.Builder
	b.Grow(len(stemRaw))
	prevDash := false
	for i := 0; i < len(stemRaw); i++ {
		c := stemRaw[i]
		isAllowed := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if isAllowed {
			b.WriteByte(c)
			prevDash = (c == '-')
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	stem := strings.Trim(b.String(), ".-_")
	if len(stem) > maxAssetStemLen {
		stem = strings.TrimRight(stem[:maxAssetStemLen], ".-_")
	}
	if stem == "" {
		var rnd [4]byte
		if _, rerr := randRead(rnd[:]); rerr != nil {
			panic(fmt.Sprintf("starline: crypto/rand.Read failed: %v", rerr))
		}
		stem = "asset-" + hex.EncodeToString(rnd[:])
	}
	safeName = stem + ext
	if isWindowsReservedName(safeName) {
		safeName = "asset-" + safeName
	}
	ext, ct, err = validateAssetBasename(safeName)
	if err != nil {
		return "", "", "", err
	}
	return safeName, ext, ct, nil
}

func validateSVGStyleText(css string) error {
	if len(css) > maxSVGStyleBytes {
		return errors.New("SVG style block exceeds size limit")
	}
	noCommentsEmpty := stripCSSComments(css, "")
	noCommentsSpace := stripCSSComments(css, " ")
	views := []string{
		css,
		noCommentsEmpty,
		noCommentsSpace,
		unescapeCSSForScan(noCommentsEmpty),
		unescapeCSSForScan(noCommentsSpace),
	}
	for _, v := range views {
		for _, p := range reCSSDangerPatterns {
			if p.re.MatchString(v) {
				return errors.New("SVG style contains disallowed CSS")
			}
		}
		if reCSSImportStmt.MatchString(v) {
			return errors.New("SVG style must not contain @import")
		}
		if reCSSImageSetStart.MatchString(v) {
			return errors.New("SVG style must not contain image-set()")
		}
		for _, m := range reCSSURLFunc.FindAllStringSubmatch(v, -1) {
			target := m[1]
			if target == "" {
				target = m[2]
			}
			if target == "" {
				target = m[3]
			}
			trimmed := strings.TrimSpace(target)
			if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				return errors.New("SVG style url() must reference only local #fragments")
			}
		}
	}
	return nil
}

func validateSVGContent(data []byte) error {
	if !utf8.Valid(data) {
		return errors.New("SVG must be valid UTF-8")
	}
	raw := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	if strings.ContainsRune(raw, 0) {
		return errors.New("SVG must not contain null bytes")
	}
	if reSVGRawForbidden.MatchString(raw) {
		return errors.New("SVG must not contain DOCTYPE, ENTITY, or CDATA declarations")
	}

	dec := xml.NewDecoder(strings.NewReader(raw))
	dec.Strict = true

	rootSeen := false
	depth := 0
	elemCount := 0
	inStyleDepth := 0
	var styleBuf strings.Builder

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return errors.New("invalid SVG XML syntax")
		}
		switch t := tok.(type) {
		case xml.Directive:
			return errors.New("SVG must not contain XML directives")
		case xml.ProcInst:
			if !strings.EqualFold(t.Target, "xml") {
				return errors.New("SVG must not contain processing instructions")
			}
		case xml.StartElement:
			elemCount++
			if elemCount > maxSVGElements {
				return errors.New("SVG exceeds maximum element count")
			}
			depth++
			if depth > maxSVGDepth {
				return errors.New("SVG exceeds maximum nesting depth")
			}
			local := strings.ToLower(strings.TrimSpace(t.Name.Local))
			if !rootSeen {
				if local != "svg" {
					return errors.New("invalid SVG content: root element must be <svg>")
				}
				rootSeen = true
			}
			if _, ok := allowedSVGElements[local]; !ok {
				return fmt.Errorf("SVG element <%s> is not allowed", t.Name.Local)
			}
			for _, attr := range t.Attr {
				attrLocal := strings.ToLower(strings.TrimSpace(attr.Name.Local))
				val := strings.TrimSpace(attr.Value)
				if strings.HasPrefix(attrLocal, "on") {
					return errors.New("SVG must not contain inline event handler attributes")
				}
				if attrLocal == "xmlns" || strings.HasPrefix(strings.ToLower(strings.TrimSpace(attr.Name.Space)), "xmlns") {
					continue
				}
				if attrLocal == "href" || attrLocal == "src" || attrLocal == "formaction" || attrLocal == "action" {
					if val != "" && (!strings.HasPrefix(val, "#") || strings.ContainsAny(val, " \t\r\n")) {
						return errors.New("SVG href attributes must reference only local #fragments")
					}
					continue
				}
				if attrLocal == "style" {
					if err := validateSVGStyleText(attr.Value); err != nil {
						return err
					}
					continue
				}
				if reSVGForbiddenURL.MatchString(val) {
					return errors.New("SVG attribute contains disallowed URL scheme")
				}
				if strings.Contains(strings.ToLower(val), "url(") || strings.Contains(strings.ToLower(val), "url ") {
					for _, m := range reCSSURLFunc.FindAllStringSubmatch(val, -1) {
						target := m[1]
						if target == "" {
							target = m[2]
						}
						if target == "" {
							target = m[3]
						}
						trimmed := strings.TrimSpace(target)
						if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
							return errors.New("SVG attribute url() must reference only local #fragments")
						}
					}
				}
			}
			if local == "style" {
				inStyleDepth++
				if inStyleDepth == 1 {
					styleBuf.Reset()
				}
			}
		case xml.EndElement:
			local := strings.ToLower(strings.TrimSpace(t.Name.Local))
			if local == "style" && inStyleDepth > 0 {
				inStyleDepth--
				if inStyleDepth == 0 {
					if err := validateSVGStyleText(styleBuf.String()); err != nil {
						return err
					}
					styleBuf.Reset()
				}
			}
			if depth > 0 {
				depth--
			}
		case xml.CharData:
			if inStyleDepth > 0 {
				if styleBuf.Len()+len(t) > maxSVGStyleBytes {
					return errors.New("SVG style block exceeds size limit")
				}
				styleBuf.Write(t)
			}
		}
	}
	if !rootSeen {
		return errors.New("invalid SVG content: missing <svg> root element")
	}
	return nil
}

func validateAssetBytes(ext string, data []byte) (string, error) {
	if len(data) == 0 {
		return "", errors.New("asset file is empty")
	}
	if len(data) > maxThemeAssetBytes {
		return "", errors.New("asset file exceeds 4 MiB limit")
	}
	switch ext {
	case ".png":
		pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
		if !bytes.HasPrefix(data, pngMagic) {
			return "", errors.New("invalid PNG file signature")
		}
		return "image/png", nil
	case ".jpg", ".jpeg":
		if len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 || data[2] != 0xff {
			return "", errors.New("invalid JPEG file signature")
		}
		return "image/jpeg", nil
	case ".webp":
		if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return "", errors.New("invalid WEBP file signature")
		}
		return "image/webp", nil
	case ".svg":
		if err := validateSVGContent(data); err != nil {
			return "", err
		}
		return "image/svg+xml", nil
	default:
		return "", fmt.Errorf("unsupported asset extension %q", ext)
	}
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func checkNoSymlinkPath(p string) error {
	info, err := os.Lstat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink forbidden at %q", filepath.Base(p))
	}
	return nil
}

func (s *Server) checkThemeDirNoSymlink() error {
	themes := s.themesDir()
	if themes == "" {
		return errors.New("data directory not configured")
	}
	if err := checkNoSymlinkPath(themes); err != nil {
		return errors.New("themes directory must not be a symlink")
	}
	if err := checkNoSymlinkPath(s.themeAssetsDir()); err != nil {
		return errors.New("theme assets directory must not be a symlink")
	}
	return nil
}

func resolveSafeChildPath(dir, name string) (string, error) {
	if err := checkNoSymlinkPath(filepath.Dir(dir)); err != nil {
		return "", errors.New("themes directory must not be a symlink")
	}
	if err := checkNoSymlinkPath(dir); err != nil {
		return "", errors.New("theme assets directory must not be a symlink")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	absTarget, err := filepath.Abs(filepath.Join(absDir, name))
	if err != nil {
		return "", err
	}
	if filepath.Dir(absTarget) != absDir {
		return "", errors.New("path escapes theme assets directory")
	}
	if evalDir, err := filepath.EvalSymlinks(absDir); err == nil {
		if evalTarget, err := filepath.EvalSymlinks(absTarget); err == nil {
			if filepath.Dir(evalTarget) != evalDir {
				return "", errors.New("path escapes theme assets directory")
			}
		} else if !os.IsNotExist(err) {
			return "", errors.New("failed to resolve theme asset path")
		}
	} else if !os.IsNotExist(err) {
		return "", errors.New("failed to resolve theme assets directory")
	}
	return absTarget, nil
}

func (s *Server) buildThemeStatus() (ThemeStatusResponse, error) {
	dir := s.themesDir()
	resp := ThemeStatusResponse{
		Dir:    dir,
		Assets: []ThemeAssetDTO{},
	}
	if dir == "" {
		return resp, errors.New("data directory not configured")
	}
	if info, err := os.Lstat(s.customCSSPath()); err == nil && info.Mode().IsRegular() {
		resp.HasCustomCSS = true
		resp.CustomCSSBytes = info.Size()
	}
	entries, err := os.ReadDir(s.themeAssetsDir())
	if err != nil {
		if os.IsNotExist(err) {
			return resp, nil
		}
		return resp, err
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		_, ct, verr := validateAssetBasename(name)
		if verr != nil {
			continue
		}
		info, ierr := entry.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			continue
		}
		resp.Assets = append(resp.Assets, ThemeAssetDTO{
			Name:        name,
			Size:        info.Size(),
			ContentType: ct,
			URL:         "/api/theme/assets/" + name,
		})
	}
	sort.Slice(resp.Assets, func(i, j int) bool {
		return resp.Assets[i].Name < resp.Assets[j].Name
	})
	return resp, nil
}

// GET /api/theme/status
func (s *Server) handleThemeStatus(w http.ResponseWriter, r *http.Request) {
	if s.themesDir() == "" {
		writeError(w, http.StatusServiceUnavailable, "data directory not configured")
		return
	}
	resp, err := s.buildThemeStatus()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

// GET /api/theme/custom.css
func (s *Server) handleGetCustomCSS(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	cssPath := s.customCSSPath()
	if cssPath == "" {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := checkNoSymlinkPath(s.themesDir()); err != nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	info, err := os.Lstat(cssPath)
	if err != nil || !info.Mode().IsRegular() {
		w.WriteHeader(http.StatusOK)
		return
	}
	if info.Size() > maxCustomCSSBytes {
		if s.logs != nil {
			s.logs.Emit("theme", "warn", "blocked oversized custom.css on read")
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	f, err := os.Open(cssPath)
	if err != nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	defer f.Close()
	fInfo, err := f.Stat()
	if err != nil || !os.SameFile(info, fInfo) || !fInfo.Mode().IsRegular() || fInfo.Size() > maxCustomCSSBytes {
		w.WriteHeader(http.StatusOK)
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxCustomCSSBytes+1))
	if err != nil || len(data) > maxCustomCSSBytes {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := validateCustomCSS(string(data)); err != nil {
		if s.logs != nil {
			s.logs.Emit("theme", "warn", "blocked unsafe custom.css on read: "+redact.Text(err.Error()))
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// PUT /api/theme/custom.css
func (s *Server) handlePutCustomCSS(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	cssPath := s.customCSSPath()
	if cssPath == "" {
		writeError(w, http.StatusServiceUnavailable, "data directory not configured")
		return
	}
	if err := checkNoSymlinkPath(s.themesDir()); err != nil {
		writeError(w, http.StatusBadRequest, "themes directory must not be a symlink")
		return
	}

	var css string
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, _ := mime.ParseMediaType(ct)

	switch strings.ToLower(mediaType) {
	case "application/json":
		var req putCustomCSSRequest
		if err := decodeJSONBody(w, r, maxCustomCSSBytes*2+4096, &req, true); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
			return
		}
		css = req.CSS
	case "text/css", "text/plain":
		defer r.Body.Close()
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCustomCSSBytes+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "custom CSS exceeds 256 KiB limit")
			return
		}
		css = string(raw)
	default:
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json, text/css, or text/plain")
		return
	}

	if err := validateCustomCSS(css); err != nil {
		s.writeAudit(r.Context(), r, "theme.css.update", "custom.css", nil, map[string]any{"bytes": len(css)}, "err", started, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := atomicWriteFile(cssPath, []byte(css), 0o600); err != nil {
		s.writeAudit(r.Context(), r, "theme.css.update", "custom.css", nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, "failed to write custom.css: "+err.Error())
		return
	}

	status, err := s.buildThemeStatus()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.writeAudit(r.Context(), r, "theme.css.update", "custom.css", nil, map[string]any{"bytes": len(css)}, "ok", started, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"dir":              status.Dir,
		"has_custom_css":   status.HasCustomCSS,
		"custom_css_bytes": status.CustomCSSBytes,
		"assets":           status.Assets,
	})
}

// DELETE /api/theme/custom.css
func (s *Server) handleDeleteCustomCSS(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	cssPath := s.customCSSPath()
	if cssPath == "" {
		writeError(w, http.StatusServiceUnavailable, "data directory not configured")
		return
	}
	if err := checkNoSymlinkPath(s.themesDir()); err != nil {
		writeError(w, http.StatusBadRequest, "themes directory must not be a symlink")
		return
	}
	if err := os.Remove(cssPath); err != nil && !os.IsNotExist(err) {
		s.writeAudit(r.Context(), r, "theme.css.delete", "custom.css", nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, "failed to delete custom.css: "+err.Error())
		return
	}
	s.writeAudit(r.Context(), r, "theme.css.delete", "custom.css", nil, map[string]any{"deleted": true}, "ok", started, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"has_custom_css":   false,
		"custom_css_bytes": int64(0),
	})
}

// GET /api/theme/assets/{name}
func (s *Server) handleGetThemeAsset(w http.ResponseWriter, r *http.Request) {
	dir := s.themeAssetsDir()
	if dir == "" {
		writeError(w, http.StatusServiceUnavailable, "data directory not configured")
		return
	}
	name := r.PathValue("name")
	ext, ct, err := validateAssetBasename(name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := resolveSafeChildPath(dir, name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			writeError(w, http.StatusNotFound, "theme asset not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !info.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "invalid theme asset")
		return
	}
	if info.Size() > maxThemeAssetBytes {
		writeError(w, http.StatusBadRequest, "theme asset exceeds 4 MiB limit")
		return
	}
	f, err := os.Open(target)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()
	fInfo, err := f.Stat()
	if err != nil || !os.SameFile(info, fInfo) || !fInfo.Mode().IsRegular() {
		writeError(w, http.StatusBadRequest, "invalid theme asset")
		return
	}
	if fInfo.Size() > maxThemeAssetBytes {
		writeError(w, http.StatusBadRequest, "theme asset exceeds 4 MiB limit")
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, maxThemeAssetBytes+1))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if int64(len(data)) > maxThemeAssetBytes {
		writeError(w, http.StatusBadRequest, "theme asset exceeds 4 MiB limit")
		return
	}
	if ext == ".svg" {
		if err := validateSVGContent(data); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		w.Header().Set("Content-Security-Policy", svgSandboxCSP)
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func decodeBase64Asset(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("data_base64 is required")
	}
	// Accept optional data URI prefix such as "data:image/png;base64,...".
	if strings.HasPrefix(strings.ToLower(s), "data:") {
		idx := strings.Index(s, ",")
		if idx < 0 || !strings.Contains(strings.ToLower(s[:idx]), ";base64") {
			return nil, errors.New("invalid data URI encoding")
		}
		s = s[idx+1:]
	}
	// Remove whitespace/newlines from wrapped base64.
	s = strings.Map(func(r rune) rune {
		if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, s)
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, errors.New("invalid base64 payload")
	}
	return data, nil
}

// POST /api/theme/assets
func (s *Server) handleUploadThemeAsset(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	dir := s.themeAssetsDir()
	if dir == "" {
		writeError(w, http.StatusServiceUnavailable, "data directory not configured")
		return
	}

	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, _ := mime.ParseMediaType(ct)

	var rawName string
	var data []byte

	switch strings.ToLower(mediaType) {
	case "application/json":
		var req uploadThemeAssetJSONRequest
		if err := decodeJSONBody(w, r, maxThemeAssetJSONBody, &req, true); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON request body: "+err.Error())
			return
		}
		rawName = req.Name
		var err error
		data, err = decodeBase64Asset(req.DataBase64)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	case "multipart/form-data":
		r.Body = http.MaxBytesReader(w, r.Body, maxThemeAssetFormBody)
		if err := r.ParseMultipartForm(maxThemeAssetBytes); err != nil {
			writeError(w, http.StatusBadRequest, "failed to parse multipart upload (max 4 MiB): "+err.Error())
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		file, header, err := r.FormFile("file")
		if err != nil {
			file, header, err = r.FormFile("asset")
			if err != nil {
				writeError(w, http.StatusBadRequest, "multipart field 'file' is required")
				return
			}
		}
		defer file.Close()
		rawName = strings.TrimSpace(r.FormValue("name"))
		if rawName == "" && header != nil {
			rawName = header.Filename
		}
		data, err = io.ReadAll(io.LimitReader(file, maxThemeAssetBytes+1))
		if err != nil {
			writeError(w, http.StatusBadRequest, "failed to read uploaded file: "+err.Error())
			return
		}
	default:
		writeError(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json or multipart/form-data")
		return
	}

	safeName, ext, _, err := sanitizeAssetFilename(rawName)
	if err != nil {
		s.writeAudit(r.Context(), r, "theme.asset.upload", redact.Text(rawName), nil, nil, "err", started, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	assetCT, err := validateAssetBytes(ext, data)
	if err != nil {
		s.writeAudit(r.Context(), r, "theme.asset.upload", safeName, nil, map[string]any{"size": len(data)}, "err", started, err.Error())
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	target, err := resolveSafeChildPath(dir, safeName)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := atomicWriteFile(target, data, 0o600); err != nil {
		s.writeAudit(r.Context(), r, "theme.asset.upload", safeName, nil, nil, "err", started, err.Error())
		writeError(w, http.StatusInternalServerError, "failed to save theme asset: "+err.Error())
		return
	}

	dto := ThemeAssetDTO{
		Name:        safeName,
		Size:        int64(len(data)),
		ContentType: assetCT,
		URL:         "/api/theme/assets/" + safeName,
	}
	s.writeAudit(r.Context(), r, "theme.asset.upload", safeName, nil, dto, "ok", started, "")
	writeJSON(w, http.StatusOK, dto)
}

// DELETE /api/theme/assets/{name}
func (s *Server) handleDeleteThemeAsset(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	dir := s.themeAssetsDir()
	if dir == "" {
		writeError(w, http.StatusServiceUnavailable, "data directory not configured")
		return
	}
	name := r.PathValue("name")
	if _, _, err := validateAssetBasename(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	target, err := resolveSafeChildPath(dir, name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if info, err := os.Lstat(target); err == nil {
		if !info.Mode().IsRegular() {
			writeError(w, http.StatusBadRequest, "invalid theme asset")
			return
		}
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			s.writeAudit(r.Context(), r, "theme.asset.delete", name, nil, nil, "err", started, err.Error())
			writeError(w, http.StatusInternalServerError, "failed to delete theme asset: "+err.Error())
			return
		}
	} else if !os.IsNotExist(err) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.writeAudit(r.Context(), r, "theme.asset.delete", name, nil, map[string]any{"deleted": true}, "ok", started, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":   true,
		"name": name,
	})
}
