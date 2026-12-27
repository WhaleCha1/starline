package api

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// CI runs the built console client against a private database and fake kernel.
// No real control token, proxy changes or upstream subscriptions are needed.
func TestAgentSetupCLI(t *testing.T) {
	cli := os.Getenv("STARLINE_TEST_CLI")
	if cli == "" {
		t.Skip("set STARLINE_TEST_CLI to the absolute path of the built console client")
	}
	if !filepath.IsAbs(cli) {
		t.Fatal("expected an absolute CLI path")
	}
	_, ts, k, proxy, token := newP2ATestEnv(t)
	run := func(input string, args ...string) map[string]any {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), cli, append([]string{"--addr", ts.URL, "--json", "--compact"}, args...)...)
		cmd.Env = append(os.Environ(), "STARLINE_AUTH_TOKEN="+token)
		cmd.Stdin = strings.NewReader(input)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if bytes.Contains(out, []byte("private-value")) || strings.Contains(stderr.String(), "private-value") {
			t.Fatal("CLI exposed source contents")
		}
		if err != nil {
			t.Fatalf("%s: %v %s", args[0], err, stderr.String())
		}
		var result map[string]any
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	check := func(step string, count int) {
		t.Helper()
		d := run("", "doctor")
		if d["next_step"] != step || d["system_proxy"] != "off" || len(d["profiles"].([]any)) != count {
			t.Fatal(d)
		}
	}
	check("choose_source", 0)
	path := filepath.Join(t.TempDir(), "source file.yaml")
	if err := os.WriteFile(path, []byte(websiteFixture+"\n# private-value\n"), 0600); err != nil {
		t.Fatal(err)
	}
	preview := run("", "profile", "migration", "preview", path)
	selection := preview["profiles"].([]any)[0].(map[string]any)["selection"].(string)
	args := []string{"profile", "migration", "import", path, "--selection", selection}
	run("", append(args, "--dry-run")...)
	check("choose_source", 0)
	saved := run("", append(args, "--yes")...)
	id := saved["profile"].(map[string]any)["id"].(string)
	check("review_candidates", 1)
	run("", "profile", "compile-preview", id)
	run("", "profile", "activate", id)
	check("start_kernel", 1)
	run("", "kernel", "start")
	check("verify_traffic", 1)
	remote := run("https://example.org/private-value\n", "profile", "add", "--name", "Work", "--url-stdin", "--fetch=false", "--interval-min", "0")
	if remote["active"] != false || remote["has_content"] != false {
		t.Fatal(remote)
	}
	check("verify_traffic", 2)
	if k.reloadedCount != 1 || proxy.settings.Enabled {
		t.Fatal("unexpected kernel or proxy change")
	}
}
