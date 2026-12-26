package yamlguard

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnmarshalSafeRejectsAliasBombsAndExcessiveStructure(t *testing.T) {
	// 1. Exponential billion-laughs alias bomb (< 1 KiB).
	var bomb strings.Builder
	bomb.WriteString("a0: &a0 [x, x]\n")
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&bomb, "a%d: &a%d [*a%d, *a%d]\n", i, i, i-1, i-1)
	}
	var out map[string]any
	if err := UnmarshalSafe([]byte(bomb.String()), &out, Options{}); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for exponential alias bomb, got: %v", err)
	}

	// 2. Recursive/cyclic alias.
	cyclic := []byte("a: &a\n  b: *a\n")
	if err := UnmarshalSafe(cyclic, &out, Options{}); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for recursive alias, got: %v", err)
	}

	// 3. Merge-key exponential bomb.
	var mergeBomb strings.Builder
	mergeBomb.WriteString("m0: &m0 {k0: v}\n")
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&mergeBomb, "m%d: &m%d {<<: *m%d, k%d: *m%d}\n", i, i, i-1, i, i-1)
	}
	if err := UnmarshalSafe([]byte(mergeBomb.String()), &out, Options{}); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for merge-key alias bomb, got: %v", err)
	}

	// 4. Excessive alias count.
	var manyAliases strings.Builder
	manyAliases.WriteString("base: &base [1]\nitems:\n")
	for i := 0; i <= DefaultMaxAliases; i++ {
		manyAliases.WriteString("  - *base\n")
	}
	if err := UnmarshalSafe([]byte(manyAliases.String()), &out, Options{}); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for excessive alias count, got: %v", err)
	}

	// 5. Deep nesting.
	deep := strings.Repeat("[", DefaultMaxDepth+1) + "1" + strings.Repeat("]", DefaultMaxDepth+1)
	if err := UnmarshalSafe([]byte(deep), &out, Options{}); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for deep nesting, got: %v", err)
	}

	// 6. Byte-size limit.
	if err := UnmarshalSafe([]byte("a: b\n"), &out, Options{MaxBytes: 3}); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for oversized YAML, got: %v", err)
	}

	// 7. Legitimate anchor reuse still passes.
	valid := []byte("base: &base\n  type: select\n  proxies: [DIRECT]\nproxy-groups:\n  - <<: *base\n    name: G1\n")
	out = nil
	if err := UnmarshalSafe(valid, &out, Options{}); err != nil {
		t.Fatalf("expected valid anchored YAML to pass, got: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("expected 2 top-level keys, got %d", len(out))
	}

	// 8. Comment-only / empty YAML leaves destination untouched with nil error.
	var unchanged = map[string]any{"keep": true}
	if err := UnmarshalSafe([]byte("# just a comment\n"), &unchanged, Options{}); err != nil {
		t.Fatalf("expected nil error for comment-only YAML, got: %v", err)
	}
	if unchanged["keep"] != true {
		t.Fatalf("expected unchanged map for comment-only YAML, got %v", unchanged)
	}
}

func TestReadFileLimited(t *testing.T) {
	dir := t.TempDir()
	okFile := filepath.Join(dir, "ok.yaml")
	if err := os.WriteFile(okFile, []byte("a: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := ReadFileLimited(okFile, 16)
	if err != nil {
		t.Fatalf("ReadFileLimited ok failed: %v", err)
	}
	if string(data) != "a: 1\n" {
		t.Fatalf("got %q, want %q", string(data), "a: 1\n")
	}
	if _, err := ReadFileLimited(okFile, 4); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for file over limit, got: %v", err)
	}
	if _, err := ReadFileLimited(dir, 1024); !errors.Is(err, ErrRejected) {
		t.Fatalf("expected ErrRejected for directory path, got: %v", err)
	}
}
