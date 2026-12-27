package profile

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"starline/internal/yamlguard"
)

const maxScriptReadBytes int64 = 1 << 20

var (
	errEmptyYAML = errors.New("empty YAML document")
	noopMainJSRe = regexp.MustCompile(`^function\s+main\s*\(\s*config(?:\s*,\s*profileName)?\s*\)\s*\{\s*return\s+config\s*;?\s*\}\s*;?$`)
)

const customJSWarningFmt = "已跳过自定义 JS 脚本 %s（未执行，可在覆写面板改用内置预设）"

// ImportedProfile represents a single YAML config or subscription file imported
// from a user-supplied local path.
type ImportedProfile struct {
	Name              string            `json:"name"`
	Current           bool              `json:"-"`
	SubscriptionURL   string            `json:"-"`
	UpdateIntervalMin *int              `json:"-"`
	SourceFile        string            `json:"source_file"`
	ContentYAML       []byte            `json:"-"`
	Warnings          []string          `json:"warnings,omitempty"`
	HasScripts        bool              `json:"has_scripts,omitempty"`
	Metadata          map[string]string `json:"metadata,omitempty"`
}

// ImportedBundle summarizes the result of ImportClashDir. Scripts are NEVER
// executed or silently discarded; they are reported in Warnings and ScriptFiles
// with HasUnsupportedScripts set to true.
type ImportedBundle struct {
	SourcePath            string            `json:"source_path"`
	Profiles              []ImportedProfile `json:"profiles"`
	ScriptFiles           []string          `json:"script_files,omitempty"`
	Warnings              []string          `json:"warnings,omitempty"`
	HasUnsupportedScripts bool              `json:"has_unsupported_scripts"`
}

func isScriptExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".js", ".mjs", ".cjs":
		return true
	default:
		return false
	}
}

func isYAMLExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".yaml", ".yml":
		return true
	default:
		return false
	}
}

func normalizeScriptKey(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.ToLower(filepath.Base(strings.ReplaceAll(s, "\\", "/")))
}

func formatCustomJSWarning(name string) string {
	clean := strings.TrimSpace(name)
	if clean == "" {
		clean = "(unnamed script)"
	}
	return fmt.Sprintf(customJSWarningFmt, clean)
}

// stripJSComments removes // line comments and /* */ block comments while
// respecting single-quoted, double-quoted, and template string literals.
func stripJSComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	const (
		stateNormal = iota
		stateLineComment
		stateBlockComment
		stateSingleQuote
		stateDoubleQuote
		stateTemplate
	)
	state := stateNormal
	for i := 0; i < len(src); i++ {
		c := src[i]
		var next byte
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch state {
		case stateNormal:
			if c == '/' && next == '/' {
				state = stateLineComment
				i++
				b.WriteByte(' ')
				continue
			}
			if c == '/' && next == '*' {
				state = stateBlockComment
				i++
				b.WriteByte(' ')
				continue
			}
			switch c {
			case '\'':
				state = stateSingleQuote
			case '"':
				state = stateDoubleQuote
			case '`':
				state = stateTemplate
			}
			b.WriteByte(c)
		case stateLineComment:
			if c == '\n' || c == '\r' {
				state = stateNormal
				b.WriteByte(c)
			}
		case stateBlockComment:
			if c == '*' && next == '/' {
				state = stateNormal
				i++
			}
		case stateSingleQuote:
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if c == '\'' {
				state = stateNormal
			}
		case stateDoubleQuote:
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if c == '"' {
				state = stateNormal
			}
		case stateTemplate:
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if c == '`' {
				state = stateNormal
			}
		}
	}
	return b.String()
}

// isNoopJSTemplate reports whether a JS script is effectively empty or matches
// Clash Verge Rev's harmless default pass-through main(config[, profileName]) stub.
func isNoopJSTemplate(data []byte) bool {
	s := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	stripped := strings.TrimSpace(stripJSComments(s))
	if stripped == "" {
		return true
	}
	return noopMainJSRe.MatchString(stripped)
}

func isPathWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func hasWindowsDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isContainedSymlinkFreeTarget(evalBase, candidate string) (string, bool) {
	if evalBase == "" {
		return "", false
	}
	evalCand, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", false
	}
	if !isPathWithin(evalBase, evalCand) {
		return "", false
	}
	info, err := os.Stat(evalCand)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return evalCand, true
}

func resolveScriptFile(baseDir, ref string) (string, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsRune(ref, 0) {
		return "", false
	}
	if filepath.IsAbs(ref) || strings.HasPrefix(ref, "/") || strings.HasPrefix(ref, "\\") || filepath.VolumeName(ref) != "" || hasWindowsDrivePrefix(ref) {
		return "", false
	}
	normalized := strings.ReplaceAll(ref, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", false
		}
	}
	evalBase, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		return "", false
	}
	rel := filepath.FromSlash(normalized)
	candidates := []string{
		filepath.Join(evalBase, "profiles", rel),
		filepath.Join(evalBase, rel),
	}
	for _, cand := range candidates {
		if resolved, ok := isContainedSymlinkFreeTarget(evalBase, cand); ok {
			return resolved, true
		}
	}
	return "", false
}

// ClashCandidate describes a standard Clash Verge installation directory found
// strictly when the user explicitly triggers detection.
type ClashCandidate struct {
	Label           string `json:"label"`
	Path            string `json:"path"`
	HasProfilesYAML bool   `json:"has_profiles_yaml"`
}

// DetectClashCandidates checks standard Clash Verge data directories ONLY when
// explicitly requested by the user. It never runs automatically at startup.
func DetectClashCandidates() []ClashCandidate {
	type probe struct {
		label string
		path  string
	}
	var probes []probe
	if appData := strings.TrimSpace(os.Getenv("APPDATA")); appData != "" {
		probes = append(probes,
			probe{label: "Clash Verge Rev", path: filepath.Join(appData, "io.github.clash-verge-rev.clash-verge-rev")},
			probe{label: "Clash Verge", path: filepath.Join(appData, "clash-verge")},
		)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		probes = append(probes,
			probe{label: "Clash Verge Rev", path: filepath.Join(home, ".local", "share", "io.github.clash-verge-rev.clash-verge-rev")},
			probe{label: "Clash Verge", path: filepath.Join(home, ".config", "clash-verge")},
		)
	}
	seen := make(map[string]bool)
	out := make([]ClashCandidate, 0, len(probes))
	for _, p := range probes {
		clean := filepath.Clean(p.path)
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			continue
		}
		seen[key] = true
		hasIndex := false
		for _, index := range []string{"profiles.yaml", "profiles.yml"} {
			if fi, err := os.Lstat(filepath.Join(clean, index)); err == nil && fi.Mode().IsRegular() {
				hasIndex = true
				break
			}
		}
		out = append(out, ClashCandidate{
			Label:           p.label,
			Path:            clean,
			HasProfilesYAML: hasIndex,
		})
	}
	return out
}

func isClashAppMetaFile(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "verge.yaml", "verge.yml",
		"clash-verge.yaml", "clash-verge.yml",
		"config.yaml", "config.yml",
		"dns_config.yaml", "dns_config.yml",
		"profiles.yaml", "profiles.yml",
		"misc.yaml", "misc.yml":
		return true
	default:
		return false
	}
}

func looksLikeMihomoConfig(root *yaml.Node) bool {
	if root == nil || root.Kind != yaml.MappingNode {
		return false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		switch strings.ToLower(strings.TrimSpace(root.Content[i].Value)) {
		case "proxies", "proxy-providers", "proxy-groups", "rules", "rule-providers":
			return true
		}
	}
	return false
}

// ImportClashDir imports Clash/Mihomo YAML profiles strictly from the explicit
// dirOrFile path provided by the caller. It never scans parent directories or
// well-known OS locations. Any .js files or script:/Script keys are recorded
// as unsupported warnings without executing or silently dropping them.
func ImportClashDir(dirOrFile string) (ImportedBundle, error) {
	return (&sourceScan{}).scan(dirOrFile)
}

// InspectMigrationSource reads compatible YAML and associated subscription
// metadata. It never contacts providers, executes scripts, or modifies files.
func InspectMigrationSource(path string) (ImportedBundle, error) {
	return (&sourceScan{migration: true}).scan(path)
}

// Per-file limits alone don't bound a directory with many valid YAML files.
// Share one budget across the index, script references and candidate profiles.
const maxSourceEntries = 4096
const maxSourceBytes = 64 << 20

var errSourceLimit = errors.New("migration source exceeds scan limit")

type sourceScan struct {
	migration bool
	bytesRead int64
	reads     int
}

func (scan *sourceScan) readFile(path string, limit int64) ([]byte, error) {
	if !scan.migration {
		return yamlguard.ReadFileLimited(path, limit)
	}
	scan.reads++
	if scan.reads > maxSourceEntries || scan.bytesRead >= maxSourceBytes {
		return nil, errSourceLimit
	}
	remaining := maxSourceBytes - scan.bytesRead
	data, err := yamlguard.ReadFileLimited(path, min(remaining, limit))
	if remaining < limit && errors.Is(err, yamlguard.ErrRejected) {
		return nil, errSourceLimit
	}
	scan.bytesRead += int64(len(data))
	return data, err
}

func (scan *sourceScan) readDir(path string) ([]os.DirEntry, error) {
	if !scan.migration {
		return os.ReadDir(path)
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	items, err := dir.ReadDir(maxSourceEntries + 1)
	if len(items) > maxSourceEntries {
		return nil, errSourceLimit
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return items, err
}

func (scan *sourceScan) scan(dirOrFile string) (ImportedBundle, error) {
	dirOrFile = strings.TrimSpace(dirOrFile)
	if dirOrFile == "" {
		return ImportedBundle{}, errors.New("import path is required")
	}
	absPath, err := filepath.Abs(dirOrFile)
	if err != nil {
		return ImportedBundle{}, fmt.Errorf("resolve import path: %w", err)
	}
	if scan.migration {
		fi, err := os.Lstat(absPath)
		if err != nil {
			return ImportedBundle{}, err
		}
		if !fi.IsDir() && !fi.Mode().IsRegular() {
			return ImportedBundle{}, errors.New("expected a regular file or directory")
		}
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return ImportedBundle{}, fmt.Errorf("stat import path: %w", err)
	}

	bundle := ImportedBundle{
		SourcePath: absPath,
		Profiles:   make([]ImportedProfile, 0),
	}

	if !info.IsDir() {
		ext := filepath.Ext(absPath)
		base := filepath.Base(absPath)
		switch {
		case isScriptExt(ext):
			data, err := scan.readFile(absPath, maxScriptReadBytes)
			if err != nil {
				return ImportedBundle{}, fmt.Errorf("read script %s: %w", base, err)
			}
			if isNoopJSTemplate(data) {
				return bundle, nil
			}
			bundle.ScriptFiles = append(bundle.ScriptFiles, base)
			bundle.HasUnsupportedScripts = true
			bundle.Warnings = append(bundle.Warnings, formatCustomJSWarning(base))
			return bundle, nil
		case isYAMLExt(ext):
			prof, compatible, err := scan.loadImportedYAMLChecked(absPath, base, "")
			if err != nil {
				if errors.Is(err, errEmptyYAML) {
					return bundle, nil
				}
				return ImportedBundle{}, err
			}
			if scan.migration && !compatible {
				return bundle, nil
			}
			bundle.Profiles = append(bundle.Profiles, prof)
			if prof.HasScripts {
				bundle.HasUnsupportedScripts = true
			}
			bundle.Warnings = append(bundle.Warnings, prof.Warnings...)
			return bundle, nil
		default:
			return ImportedBundle{}, fmt.Errorf("unsupported file extension %q (expected .yaml, .yml, or .js)", ext)
		}
	}

	evalRoot, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return ImportedBundle{}, fmt.Errorf("resolve import directory: %w", err)
	}

	// Read directory entries strictly within the user-provided directory.
	entries, err := scan.readDir(absPath)
	if err != nil {
		return ImportedBundle{}, fmt.Errorf("read import directory: %w", err)
	}

	nameByFile := make(map[string]string)
	currentFiles := make(map[string]bool)
	seenScripts := make(map[string]bool)
	hasProfilesIndex := false
	var index profilesIndex
	indexCount := 0
	// First check if a Clash Verge style profiles.yaml index exists in dirOrFile.
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.EqualFold(entry.Name(), "profiles.yaml") || strings.EqualFold(entry.Name(), "profiles.yml") {
			indexCount++
			if scan.migration && entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			indexPath := filepath.Join(absPath, entry.Name())
			safeIdx, ok := isContainedSymlinkFreeTarget(evalRoot, indexPath)
			if !ok {
				bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("skipped symlink/escaping index %s", entry.Name()))
				continue
			}
			hasProfilesIndex = true
			idx, scriptRefs, err := scan.inspectProfilesIndex(safeIdx, evalRoot)
			if errors.Is(err, errSourceLimit) {
				return ImportedBundle{}, err
			}
			if err != nil {
				// Index decode errors can include private subscription data.
				bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("failed to parse %s", entry.Name()))
				continue
			}
			if scan.migration {
				index = idx
			} else {
				for _, it := range idx.Items {
					file, name := strings.TrimSpace(it.File), strings.TrimSpace(it.Name)
					if file != "" && name != "" {
						nameByFile[strings.ToLower(filepath.Base(file))] = name
						nameByFile[strings.ToLower(filepath.ToSlash(file))] = name
					}
					if current := strings.TrimSpace(idx.Current); current != "" && current == strings.TrimSpace(it.UID) && file != "" {
						clear(currentFiles)
						currentFiles[strings.ToLower(filepath.Base(file))] = true
						currentFiles[strings.ToLower(filepath.ToSlash(file))] = true
					}
				}
			}
			for _, ref := range scriptRefs {
				key := normalizeScriptKey(ref)
				if key != "" && seenScripts[key] {
					continue
				}
				if key != "" {
					seenScripts[key] = true
				}
				bundle.HasUnsupportedScripts = true
				bundle.ScriptFiles = append(bundle.ScriptFiles, ref)
				bundle.Warnings = append(bundle.Warnings, formatCustomJSWarning(ref))
			}
		}
	}

	// Collect immediate YAML/JS files and optional profiles/ subdirectory.
	scanDirs := []struct {
		dir    string
		prefix string
	}{
		{dir: absPath, prefix: ""},
	}
	profilesSub := filepath.Join(absPath, "profiles")
	hasProfilesSub := false
	if subInfo, err := os.Stat(profilesSub); err == nil && subInfo.IsDir() {
		if evalSub, errE := filepath.EvalSymlinks(profilesSub); errE == nil && isPathWithin(evalRoot, evalSub) {
			hasProfilesSub = true
			scanDirs = append(scanDirs, struct {
				dir    string
				prefix string
			}{dir: evalSub, prefix: "profiles/"})
		} else {
			bundle.Warnings = append(bundle.Warnings, "skipped symlink/escaping profiles directory")
		}
	}

	var indexed map[string]migrationEntry
	if scan.migration && indexCount == 1 {
		indexed = index.migrationEntries(hasProfilesSub, entries)
	}
	for _, sd := range scanDirs {
		dirEntries := entries
		if sd.prefix != "" {
			dirEntries, err = scan.readDir(sd.dir)
			if errors.Is(err, errSourceLimit) {
				return ImportedBundle{}, err
			}
		}
		if err != nil {
			bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("skip unreadable directory %s: %v", sd.prefix, err))
			continue
		}
		// Windows resolves names case-insensitively. A case-sensitive source
		// may contain two files that map to one indexed path.
		if len(indexed) > 0 {
			seen := map[string]bool{}
			for _, entry := range dirEntries {
				key := strings.ToLower(sd.prefix + entry.Name())
				if _, listed := indexed[key]; listed && seen[key] {
					indexed[key] = migrationEntry{}
				}
				seen[key] = true
			}
		}
		for _, entry := range dirEntries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			// Skip index file already inspected for metadata, and skip Clash Verge GUI/app
			// metadata YAML files when importing a Clash Verge directory with profiles/.
			if sd.prefix == "" && (strings.EqualFold(name, "profiles.yaml") || strings.EqualFold(name, "profiles.yml")) {
				continue
			}
			if sd.prefix == "" && (hasProfilesIndex || hasProfilesSub) && !scan.migration && isClashAppMetaFile(name) {
				continue
			}
			relName := sd.prefix + name
			fullPath := filepath.Join(sd.dir, name)
			ext := filepath.Ext(name)

			if isScriptExt(ext) {
				safeScript, ok := isContainedSymlinkFreeTarget(evalRoot, fullPath)
				if !ok {
					bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("skipped symlink/escaping script %s", relName))
					continue
				}
				data, rErr := scan.readFile(safeScript, maxScriptReadBytes)
				if errors.Is(rErr, errSourceLimit) {
					return ImportedBundle{}, rErr
				}
				if rErr == nil && isNoopJSTemplate(data) {
					continue
				}
				key := normalizeScriptKey(relName)
				if key != "" && seenScripts[key] {
					continue
				}
				if key != "" {
					seenScripts[key] = true
				}
				bundle.ScriptFiles = append(bundle.ScriptFiles, relName)
				bundle.HasUnsupportedScripts = true
				bundle.Warnings = append(bundle.Warnings, formatCustomJSWarning(name))
				continue
			}

			if !isYAMLExt(ext) {
				continue
			}

			key := strings.ToLower(relName)
			meta, listed := indexed[key]
			if len(indexed) > 0 && !listed {
				continue
			}
			if scan.migration && entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			safeYAML, ok := isContainedSymlinkFreeTarget(evalRoot, fullPath)
			if !ok {
				bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("skipped symlink/escaping YAML %s", relName))
				continue
			}
			displayName := nameByFile[strings.ToLower(name)]
			if displayName == "" {
				displayName = nameByFile[strings.ToLower(relName)]
			}
			if listed {
				displayName = meta.name
				if !strings.EqualFold(safeYAML, filepath.Join(evalRoot, relName)) {
					continue
				}
			}
			prof, isMihomo, err := scan.loadImportedYAMLChecked(safeYAML, relName, displayName)
			if errors.Is(err, errSourceLimit) {
				return ImportedBundle{}, err
			}
			if err != nil {
				if errors.Is(err, errEmptyYAML) {
					continue
				}
				bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("skipped invalid YAML %s: %v", relName, err))
				continue
			}
			if (scan.migration || hasProfilesIndex || hasProfilesSub) && !isMihomo {
				// Skip non-proxy auxiliary YAML (e.g. Merge.yaml or GUI settings) in directory imports.
				continue
			}
			if prof.HasScripts {
				bundle.HasUnsupportedScripts = true
			}
			if listed {
				prof.Current = meta.current
				prof.SubscriptionURL = meta.url
				prof.UpdateIntervalMin = meta.interval
			}
			bundle.Warnings = append(bundle.Warnings, prof.Warnings...)
			bundle.Profiles = append(bundle.Profiles, prof)
		}
	}

	if !scan.migration {
		for i := range bundle.Profiles {
			p := &bundle.Profiles[i]
			p.Current = currentFiles[strings.ToLower(filepath.Base(p.SourceFile))] || currentFiles[strings.ToLower(filepath.ToSlash(p.SourceFile))]
		}
	}
	sort.Slice(bundle.Profiles, func(i, j int) bool {
		ci, cj := bundle.Profiles[i].Current, bundle.Profiles[j].Current
		if ci != cj {
			return ci
		}
		if bundle.Profiles[i].Name != bundle.Profiles[j].Name {
			return bundle.Profiles[i].Name < bundle.Profiles[j].Name
		}
		return bundle.Profiles[i].SourceFile < bundle.Profiles[j].SourceFile
	})
	sort.Strings(bundle.ScriptFiles)

	return bundle, nil
}

func (scan *sourceScan) loadImportedYAMLChecked(fullPath, relName, displayName string) (ImportedProfile, bool, error) {
	data, err := scan.readFile(fullPath, yamlguard.DefaultMaxBytes)
	if err != nil {
		return ImportedProfile{}, false, fmt.Errorf("read %s: %w", relName, err)
	}
	root, err := yamlguard.ParseNodeSafe(data, yamlguard.Options{})
	if err != nil {
		return ImportedProfile{}, false, fmt.Errorf("parse YAML %s: %w", relName, err)
	}
	if len(root.Content) == 0 {
		// Pure comment or empty YAML (e.g. Clash Verge default Merge template m*.yaml).
		return ImportedProfile{}, false, errEmptyYAML
	}
	if root.Content[0].Kind == yaml.ScalarNode && root.Content[0].Tag == "!!null" && strings.TrimSpace(root.Content[0].Value) == "" {
		return ImportedProfile{}, false, errEmptyYAML
	}
	if root.Content[0].Kind != yaml.MappingNode {
		return ImportedProfile{}, false, fmt.Errorf("YAML %s must be a mapping document", relName)
	}

	name := strings.TrimSpace(displayName)
	if name == "" {
		base := filepath.Base(relName)
		name = strings.TrimSuffix(base, filepath.Ext(base))
	}

	scriptKeys := detectScriptKeys(root.Content[0], "")
	prof := ImportedProfile{
		Name:        name,
		SourceFile:  relName,
		ContentYAML: data,
		Metadata:    map[string]string{},
	}
	if len(scriptKeys) > 0 {
		prof.HasScripts = true
		sort.Strings(scriptKeys)
		for _, k := range scriptKeys {
			prof.Warnings = append(prof.Warnings, fmt.Sprintf("%s contains unsupported script field %q (not executed)", relName, k))
		}
	}
	return prof, looksLikeMihomoConfig(root.Content[0]), nil
}

func detectScriptKeys(node *yaml.Node, prefix string) []string {
	if node == nil {
		return nil
	}
	var hits []string
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			kNode := node.Content[i]
			vNode := node.Content[i+1]
			key := strings.TrimSpace(kNode.Value)
			lowerKey := strings.ToLower(key)
			fullKey := key
			if prefix != "" {
				fullKey = prefix + "." + key
			}
			if lowerKey == "script" || lowerKey == "scripts" {
				hits = append(hits, fullKey)
				continue
			}
			if vNode.Kind == yaml.ScalarNode {
				valLower := strings.ToLower(strings.TrimSpace(vNode.Value))
				if strings.HasSuffix(valLower, ".js") || strings.HasSuffix(valLower, ".mjs") || strings.HasSuffix(valLower, ".cjs") {
					if lowerKey == "file" || lowerKey == "path" || lowerKey == "src" {
						hits = append(hits, fullKey)
					}
				}
			}
			if vNode.Kind == yaml.MappingNode || vNode.Kind == yaml.SequenceNode {
				hits = append(hits, detectScriptKeys(vNode, fullKey)...)
			}
		}
	case yaml.SequenceNode:
		for idx, item := range node.Content {
			itemPrefix := fmt.Sprintf("%s[%d]", prefix, idx)
			hits = append(hits, detectScriptKeys(item, itemPrefix)...)
		}
	}
	return hits
}

type profilesIndex struct {
	Current string      `yaml:"current"`
	Items   []indexItem `yaml:"items"`
}

type indexItem struct {
	UID    string    `yaml:"uid"`
	Name   string    `yaml:"name"`
	File   string    `yaml:"file"`
	Type   string    `yaml:"type"`
	URL    yaml.Node `yaml:"url"`
	Option yaml.Node `yaml:"option"`
}

type migrationEntry struct {
	name     string
	current  bool
	url      string
	interval *int
}

// The index can only refer to files in the two directories we already scan.
// Never match an arbitrary path by basename or treat a provider URL as a subscription.
func (idx profilesIndex) migrationEntries(hasSub bool, entries []os.DirEntry) map[string]migrationEntry {
	rootFiles := map[string]bool{}
	for _, e := range entries {
		rootFiles[strings.ToLower(e.Name())] = true
	}
	ids := map[string]int{}
	for _, it := range idx.Items {
		ids[strings.TrimSpace(it.UID)]++
	}
	out := map[string]migrationEntry{}
	seen := map[string]bool{}
	for _, it := range idx.Items {
		file := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(it.File), `\`, "/"))
		base := strings.TrimPrefix(file, "profiles/")
		if strings.ContainsAny(base, "/:\x00") || !isYAMLExt(filepath.Ext(base)) {
			continue
		}
		ambiguous := false
		if hasSub && file == base {
			ambiguous = rootFiles[base]
			file = "profiles/" + base
		}
		typ := strings.ToLower(strings.TrimSpace(it.Type))
		eligible := typ == "local" || typ == "remote"
		if seen[file] {
			if _, listed := out[file]; listed || eligible {
				out[file] = migrationEntry{}
			}
			continue
		}
		seen[file] = true
		if !eligible {
			continue
		}
		uid := strings.TrimSpace(it.UID)
		if ambiguous || (uid != "" && ids[uid] > 1) {
			out[file] = migrationEntry{}
			continue
		}
		m := migrationEntry{name: strings.TrimSpace(it.Name), current: uid != "" && uid == strings.TrimSpace(idx.Current)}
		if typ == "remote" && it.URL.ShortTag() == "!!str" {
			raw := strings.TrimSpace(it.URL.Value)
			if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil {
				m.url = raw
				m.interval = it.updateInterval()
			}
		}
		out[file] = m
	}
	return out
}

func (it indexItem) updateInterval() *int {
	var opt struct {
		Enabled         *bool `yaml:"update_enabled"`
		AllowAutoUpdate *bool `yaml:"allow_auto_update"`
		Interval        *int  `yaml:"update_interval"`
	}
	if it.Option.Kind != yaml.MappingNode {
		return nil
	}
	err := it.Option.Decode(&opt)
	if (opt.Enabled != nil && !*opt.Enabled) || (opt.AllowAutoUpdate != nil && !*opt.AllowAutoUpdate) {
		return new(int)
	}
	if err != nil || (opt.Interval != nil && (*opt.Interval < 0 || *opt.Interval > 7*24*60)) {
		return nil
	}
	return opt.Interval
}

func (scan *sourceScan) inspectProfilesIndex(indexPath, baseDir string) (profilesIndex, []string, error) {
	data, err := scan.readFile(indexPath, 1<<20)
	if err != nil {
		return profilesIndex{}, nil, err
	}
	var idx profilesIndex
	if err := yamlguard.UnmarshalSafe(data, &idx, yamlguard.Options{MaxBytes: 1 << 20}); err != nil {
		return profilesIndex{}, nil, err
	}
	if scan.migration && len(idx.Items) > maxSourceEntries {
		return profilesIndex{}, nil, errSourceLimit
	}
	var scriptRefs []string
	for _, it := range idx.Items {
		file := strings.TrimSpace(it.File)
		typ := strings.ToLower(strings.TrimSpace(it.Type))
		name := strings.TrimSpace(it.Name)
		if typ == "script" || isScriptExt(filepath.Ext(file)) {
			if file != "" {
				if resolved, ok := resolveScriptFile(baseDir, file); ok {
					scriptData, rErr := scan.readFile(resolved, maxScriptReadBytes)
					if errors.Is(rErr, errSourceLimit) {
						return profilesIndex{}, nil, rErr
					}
					if rErr == nil && isNoopJSTemplate(scriptData) {
						continue
					}
				}
			}
			label := file
			if label != "" {
				label = filepath.Base(filepath.ToSlash(label))
			} else {
				label = name
			}
			if label == "" {
				label = "(unnamed script)"
			}
			scriptRefs = append(scriptRefs, label)
		}
	}
	return idx, scriptRefs, nil
}
