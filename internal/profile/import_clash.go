package profile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// ImportedProfile represents a single YAML config or subscription file imported
// from a user-supplied local path.
type ImportedProfile struct {
	Name        string            `json:"name"`
	SourceFile  string            `json:"source_file"`
	ContentYAML []byte            `json:"-"`
	Warnings    []string          `json:"warnings,omitempty"`
	HasScripts  bool              `json:"has_scripts,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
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

// ImportClashDir imports Clash/Mihomo YAML profiles strictly from the explicit
// dirOrFile path provided by the caller. It never scans parent directories or
// well-known OS locations. Any .js files or script:/Script keys are recorded
// as unsupported warnings without executing or silently dropping them.
func ImportClashDir(dirOrFile string) (ImportedBundle, error) {
	dirOrFile = strings.TrimSpace(dirOrFile)
	if dirOrFile == "" {
		return ImportedBundle{}, errors.New("import path is required")
	}
	absPath, err := filepath.Abs(dirOrFile)
	if err != nil {
		return ImportedBundle{}, fmt.Errorf("resolve import path: %w", err)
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
			bundle.ScriptFiles = append(bundle.ScriptFiles, base)
			bundle.HasUnsupportedScripts = true
			bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("unsupported script file detected and not executed: %s", base))
			return bundle, nil
		case isYAMLExt(ext):
			prof, err := loadImportedYAML(absPath, base, "")
			if err != nil {
				return ImportedBundle{}, err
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

	// Read directory entries strictly within the user-provided directory.
	entries, err := os.ReadDir(absPath)
	if err != nil {
		return ImportedBundle{}, fmt.Errorf("read import directory: %w", err)
	}

	nameByFile := make(map[string]string)
	// First check if a Clash Verge style profiles.yaml index exists in dirOrFile.
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.EqualFold(entry.Name(), "profiles.yaml") || strings.EqualFold(entry.Name(), "profiles.yml") {
			indexPath := filepath.Join(absPath, entry.Name())
			metaNames, scriptRefs, warns, err := inspectProfilesIndex(indexPath)
			if err != nil {
				bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("failed to parse %s: %v", entry.Name(), err))
				continue
			}
			for k, v := range metaNames {
				nameByFile[k] = v
			}
			if len(scriptRefs) > 0 {
				bundle.HasUnsupportedScripts = true
				bundle.ScriptFiles = append(bundle.ScriptFiles, scriptRefs...)
			}
			bundle.Warnings = append(bundle.Warnings, warns...)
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
	if subInfo, err := os.Stat(profilesSub); err == nil && subInfo.IsDir() {
		scanDirs = append(scanDirs, struct {
			dir    string
			prefix string
		}{dir: profilesSub, prefix: "profiles/"})
	}

	seenScripts := make(map[string]bool)
	for _, sf := range bundle.ScriptFiles {
		seenScripts[strings.ToLower(sf)] = true
	}

	for _, sd := range scanDirs {
		dirEntries, err := os.ReadDir(sd.dir)
		if err != nil {
			bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("skip unreadable directory %s: %v", sd.prefix, err))
			continue
		}
		for _, entry := range dirEntries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			// Skip index file already inspected for metadata.
			if sd.prefix == "" && (strings.EqualFold(name, "profiles.yaml") || strings.EqualFold(name, "profiles.yml")) {
				continue
			}
			relName := sd.prefix + name
			fullPath := filepath.Join(sd.dir, name)
			ext := filepath.Ext(name)

			if isScriptExt(ext) {
				if !seenScripts[strings.ToLower(relName)] && !seenScripts[strings.ToLower(name)] {
					seenScripts[strings.ToLower(relName)] = true
					bundle.ScriptFiles = append(bundle.ScriptFiles, relName)
				}
				bundle.HasUnsupportedScripts = true
				bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("unsupported script file detected and not executed: %s", relName))
				continue
			}

			if !isYAMLExt(ext) {
				continue
			}

			displayName := nameByFile[strings.ToLower(name)]
			if displayName == "" {
				displayName = nameByFile[strings.ToLower(relName)]
			}
			prof, err := loadImportedYAML(fullPath, relName, displayName)
			if err != nil {
				bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("skipped invalid YAML %s: %v", relName, err))
				continue
			}
			if prof.HasScripts {
				bundle.HasUnsupportedScripts = true
			}
			bundle.Warnings = append(bundle.Warnings, prof.Warnings...)
			bundle.Profiles = append(bundle.Profiles, prof)
		}
	}

	sort.Slice(bundle.Profiles, func(i, j int) bool {
		if bundle.Profiles[i].Name != bundle.Profiles[j].Name {
			return bundle.Profiles[i].Name < bundle.Profiles[j].Name
		}
		return bundle.Profiles[i].SourceFile < bundle.Profiles[j].SourceFile
	})
	sort.Strings(bundle.ScriptFiles)

	return bundle, nil
}

func loadImportedYAML(fullPath, relName, displayName string) (ImportedProfile, error) {
	data, err := os.ReadFile(fullPath)
	if err != nil {
		return ImportedProfile{}, fmt.Errorf("read %s: %w", relName, err)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return ImportedProfile{}, fmt.Errorf("parse YAML %s: %w", relName, err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return ImportedProfile{}, fmt.Errorf("YAML %s must be a mapping document", relName)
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
	return prof, nil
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

func inspectProfilesIndex(indexPath string) (nameByFile map[string]string, scriptRefs []string, warnings []string, err error) {
	data, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, nil, nil, err
	}
	var idx struct {
		Items []struct {
			Name string `yaml:"name"`
			File string `yaml:"file"`
			Type string `yaml:"type"`
		} `yaml:"items"`
	}
	if err := yaml.Unmarshal(data, &idx); err != nil {
		return nil, nil, nil, err
	}
	nameByFile = make(map[string]string, len(idx.Items))
	for _, it := range idx.Items {
		file := strings.TrimSpace(it.File)
		typ := strings.ToLower(strings.TrimSpace(it.Type))
		name := strings.TrimSpace(it.Name)
		if file != "" && name != "" {
			nameByFile[strings.ToLower(filepath.Base(file))] = name
			nameByFile[strings.ToLower(filepath.ToSlash(file))] = name
		}
		if typ == "script" || isScriptExt(filepath.Ext(file)) {
			label := file
			if label == "" {
				label = name
			}
			if label == "" {
				label = "(unnamed script)"
			}
			scriptRefs = append(scriptRefs, label)
			warnings = append(warnings, fmt.Sprintf("profiles index references unsupported script item %q (not executed)", label))
		}
	}
	return nameByFile, scriptRefs, warnings, nil
}
