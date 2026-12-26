// Package yamlguard provides bounded YAML reading and AST validation guards
// against alias ("billion laughs"), recursive alias, merge-key, deep nesting,
// and oversized document DoS attacks before decoding into Go values.
package yamlguard

import (
	"errors"
	"fmt"
	"io"
	"os"

	"gopkg.in/yaml.v3"
)

const (
	// DefaultMaxBytes caps YAML input size when callers do not pass a tighter limit (10 MiB).
	DefaultMaxBytes int64 = 10 << 20
	// DefaultMaxNodes caps both raw AST node count and memoized expanded node count.
	DefaultMaxNodes = 250_000
	// DefaultMaxDepth caps both raw AST nesting depth and expanded nesting depth.
	DefaultMaxDepth = 64
	// DefaultMaxAliases caps the total number of YAML alias nodes in a document.
	DefaultMaxAliases = 500
)

// ErrRejected is wrapped by all validation and size-limit errors returned by yamlguard.
var ErrRejected = errors.New("yaml rejected by safety guard")

// Options configures structural and size limits for YAML parsing and validation.
// Zero values fall back to the package defaults.
type Options struct {
	MaxBytes   int64
	MaxNodes   int
	MaxDepth   int
	MaxAliases int
}

func (o Options) normalized() Options {
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	if o.MaxNodes <= 0 {
		o.MaxNodes = DefaultMaxNodes
	}
	if o.MaxDepth <= 0 {
		o.MaxDepth = DefaultMaxDepth
	}
	if o.MaxAliases <= 0 {
		o.MaxAliases = DefaultMaxAliases
	}
	return o
}

// ReadFileLimited reads up to maxBytes from path without loading unbounded data
// into memory. Files exceeding maxBytes return an error wrapping ErrRejected.
func ReadFileLimited(path string, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	if info, err := f.Stat(); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("%w: path is a directory", ErrRejected)
		}
		if info.Size() > maxBytes {
			return nil, fmt.Errorf("%w: file size %d exceeds limit of %d bytes", ErrRejected, info.Size(), maxBytes)
		}
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: file exceeds limit of %d bytes", ErrRejected, maxBytes)
	}
	return data, nil
}

// ParseNodeSafe enforces byte-size limits, parses data into an unexpanded yaml.Node AST,
// and validates AST node count, nesting depth, alias count, cyclic aliases, and
// memoized expanded node count/height.
func ParseNodeSafe(data []byte, opts Options) (*yaml.Node, error) {
	opts = opts.normalized()
	if int64(len(data)) > opts.MaxBytes {
		return nil, fmt.Errorf("%w: YAML size %d exceeds limit of %d bytes", ErrRejected, len(data), opts.MaxBytes)
	}
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if err := ValidateNode(&root, opts); err != nil {
		return nil, err
	}
	return &root, nil
}

// UnmarshalSafe parses data safely via ParseNodeSafe and decodes the validated AST into out.
// If data is empty or comment-only, out is left untouched and nil is returned (matching yaml.Unmarshal).
func UnmarshalSafe(data []byte, out any, opts Options) error {
	root, err := ParseNodeSafe(data, opts)
	if err != nil {
		return err
	}
	if root.Kind == 0 || len(root.Content) == 0 {
		return nil
	}
	return root.Decode(out)
}

type expandStats struct {
	nodes  int
	height int
}

// ValidateNode bounds raw AST node count, nesting depth, total alias count,
// cyclic aliases, and memoized expanded node count/depth on an already-parsed
// *yaml.Node tree before decoding into Go maps/slices.
func ValidateNode(root *yaml.Node, opts Options) error {
	if root == nil {
		return nil
	}
	opts = opts.normalized()

	var rawNodes int
	var aliasCount int

	var walkRaw func(n *yaml.Node, depth int) error
	walkRaw = func(n *yaml.Node, depth int) error {
		if n == nil {
			return nil
		}
		rawNodes++
		if rawNodes > opts.MaxNodes {
			return fmt.Errorf("%w: YAML AST node count exceeds %d", ErrRejected, opts.MaxNodes)
		}
		nextDepth := depth
		if n.Kind == yaml.MappingNode || n.Kind == yaml.SequenceNode {
			nextDepth++
			if nextDepth > opts.MaxDepth {
				return fmt.Errorf("%w: YAML nesting depth exceeds %d", ErrRejected, opts.MaxDepth)
			}
		}
		if n.Kind == yaml.AliasNode {
			aliasCount++
			if aliasCount > opts.MaxAliases {
				return fmt.Errorf("%w: YAML alias count exceeds %d", ErrRejected, opts.MaxAliases)
			}
			if n.Alias == nil {
				return fmt.Errorf("%w: unresolved YAML alias", ErrRejected)
			}
			return nil
		}
		for _, child := range n.Content {
			if err := walkRaw(child, nextDepth); err != nil {
				return err
			}
		}
		return nil
	}

	if err := walkRaw(root, 0); err != nil {
		return err
	}

	inStack := make(map[*yaml.Node]bool)
	memo := make(map[*yaml.Node]expandStats)

	var expand func(n *yaml.Node) (expandStats, error)
	expand = func(n *yaml.Node) (expandStats, error) {
		if n == nil {
			return expandStats{}, nil
		}
		if inStack[n] {
			return expandStats{}, fmt.Errorf("%w: recursive YAML alias detected", ErrRejected)
		}
		if cached, ok := memo[n]; ok {
			return cached, nil
		}

		inStack[n] = true
		defer delete(inStack, n)

		var stats expandStats
		switch n.Kind {
		case yaml.AliasNode:
			if n.Alias == nil {
				return expandStats{}, fmt.Errorf("%w: unresolved YAML alias", ErrRejected)
			}
			var err error
			stats, err = expand(n.Alias)
			if err != nil {
				return expandStats{}, err
			}
		case yaml.ScalarNode:
			stats = expandStats{nodes: 1, height: 0}
		case yaml.DocumentNode:
			for _, child := range n.Content {
				cs, err := expand(child)
				if err != nil {
					return expandStats{}, err
				}
				if cs.nodes > opts.MaxNodes-stats.nodes {
					return expandStats{}, fmt.Errorf("%w: expanded YAML node count exceeds %d", ErrRejected, opts.MaxNodes)
				}
				stats.nodes += cs.nodes
				if cs.height > stats.height {
					stats.height = cs.height
				}
			}
		case yaml.MappingNode, yaml.SequenceNode:
			stats.nodes = 1
			maxChildHeight := 0
			for _, child := range n.Content {
				cs, err := expand(child)
				if err != nil {
					return expandStats{}, err
				}
				if cs.nodes > opts.MaxNodes-stats.nodes {
					return expandStats{}, fmt.Errorf("%w: expanded YAML node count exceeds %d", ErrRejected, opts.MaxNodes)
				}
				stats.nodes += cs.nodes
				if cs.height > maxChildHeight {
					maxChildHeight = cs.height
				}
			}
			stats.height = maxChildHeight + 1
			if stats.height > opts.MaxDepth {
				return expandStats{}, fmt.Errorf("%w: expanded YAML nesting depth exceeds %d", ErrRejected, opts.MaxDepth)
			}
		default:
			stats = expandStats{nodes: 1, height: 0}
		}

		memo[n] = stats
		return stats, nil
	}

	_, err := expand(root)
	return err
}
