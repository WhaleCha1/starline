package kernel

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func isRegularFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func prepareActiveConfigYAML(raw []byte, ctrlPort, mixedPort int, secret string) ([]byte, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(raw)) == 0 {
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode},
			},
		}
	} else {
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return nil, fmt.Errorf("parse YAML: %w", err)
		}
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode},
			},
		}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("config root must be a YAML mapping")
	}

	if ctrlPort > 0 {
		setMappingScalar(root, "external-controller", "!!str", fmt.Sprintf("127.0.0.1:%d", ctrlPort))
	}
	if secret != "" {
		setMappingScalar(root, "secret", "!!str", secret)
	}
	if mixedPort > 0 {
		setMappingScalar(root, "mixed-port", "!!int", strconv.Itoa(mixedPort))
	}
	// Persist selected proxy choices across restarts unless explicitly disabled.
	ensureProfileStoreSelected(root)

	if err := disableManagedTUN(root); err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("encode YAML: %w", err)
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

// Existing active/last-good files may predate the compiler guard. Always
// override the effective flag, including values inherited through YAML merges.
func disableManagedTUN(root *yaml.Node) error {
	tun := findMappingValue(root, "tun")
	if tun == nil && findMappingValue(root, "<<") == nil {
		return nil
	}
	if tun == nil || tun.Kind == yaml.AliasNode {
		// Resolve only the TUN section. Updating a shared alias target in
		// place could also disable unrelated features such as DNS.
		var effective struct {
			TUN map[string]any `yaml:"tun"`
		}
		if err := root.Decode(&effective); err != nil {
			return fmt.Errorf("resolve tun configuration: %w", err)
		}
		if effective.TUN == nil {
			return nil
		}
		if tun == nil {
			tun = &yaml.Node{}
			root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "tun"}, tun)
		}
		if err := tun.Encode(effective.TUN); err != nil {
			return fmt.Errorf("encode tun configuration: %w", err)
		}
	}
	if tun.Kind == yaml.MappingNode {
		setMappingScalar(tun, "enable", "!!bool", "false")
	}
	return nil
}

// ensureProfileStoreSelected injects `profile.store-selected: true` when the
// key is absent or null, while respecting an explicit `false`.
func ensureProfileStoreSelected(root *yaml.Node) {
	profNode := findMappingValue(root, "profile")
	if profNode == nil {
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "profile"},
			&yaml.Node{
				Kind: yaml.MappingNode,
				Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Tag: "!!str", Value: "store-selected"},
					{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
				},
			},
		)
		return
	}
	if profNode.Kind == yaml.ScalarNode && profNode.Tag == "!!null" {
		profNode.Kind = yaml.MappingNode
		profNode.Tag = "!!map"
		profNode.Value = ""
		profNode.Style = 0
		profNode.Content = []*yaml.Node{
			{Kind: yaml.ScalarNode, Tag: "!!str", Value: "store-selected"},
			{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
		}
		return
	}
	if profNode.Kind != yaml.MappingNode {
		return
	}
	existing := findMappingValue(profNode, "store-selected")
	if existing == nil {
		profNode.Content = append(profNode.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "store-selected"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"},
		)
		return
	}
	if existing.Kind == yaml.ScalarNode && (existing.Tag == "!!null" || strings.TrimSpace(existing.Value) == "") {
		existing.Tag = "!!bool"
		existing.Value = "true"
		existing.Style = 0
	}
}

func findMappingValue(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := m.Content[i]
		if k.Kind == yaml.AliasNode && k.Alias != nil {
			k = k.Alias
		}
		if k.Kind == yaml.ScalarNode && k.Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func setMappingScalar(m *yaml.Node, key, tag, value string) {
	if existing := findMappingValue(m, key); existing != nil {
		existing.Kind = yaml.ScalarNode
		existing.Tag = tag
		existing.Value = value
		existing.Style = 0
		return
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value},
	)
}

func writeTempFile(dir, pattern string, data []byte) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	tmpPath := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Chmod(0o600); err != nil {
		// On Windows Chmod may be limited, ignore non-fatal errors after write.
		_ = err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

func atomicWriteFile(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := writeTempFile(dir, ".tmp-*", data)
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		_ = err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
