package api

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/kernel"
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
	srv, ts, k, proxy, token := newP2ATestEnv(t)
	// Optional local smoke test with a verified external binary. Keep the
	// database, kernel working directory and system proxy backend isolated.
	srv.mihomoExePath, _ = os.Executable()
	core := os.Getenv("STARLINE_TEST_MIHOMO")
	archive := os.Getenv("STARLINE_TEST_MIHOMO_ZIP")
	runInstalled := archive != "" && core == "" && os.Getenv("STARLINE_TEST_RUN_INSTALLED_CORE") == "1"
	if core != "" || runInstalled {
		if !runInstalled && !filepath.IsAbs(core) {
			t.Fatal("expected absolute Mihomo path")
		}
		managed := kernel.NewManagedMihomoAdapter(kernel.ManagedOptions{ExePath: core, DataDir: srv.dataDir, MixedPort: 49633, PreferredPort: 49633, ControllerPort: 49632, PortStrategy: kernel.PortStrategyStrict})
		srv.kernel = managed
		srv.mihomoExePath = core
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := managed.Stop(ctx); err != nil {
				t.Error(err)
			}
		})
	}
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
	if archive != "" && core == "" {
		srv.mihomoExePath = ""
		check("install_kernel", 0)
		if result := run("", "kernel", "install", "--archive", archive, "--yes"); result["state"] != "ready" || result["can_install"] != false {
			t.Fatal(result)
		}
	}
	check("choose_source", 0)
	srv.logs.Warn("kernel", "private-value")
	for _, by := range []string{"app", "service", "group"} {
		if usage := run("", "usage", "--by", by, "--window", "1h"); usage["by"] != by || usage["scope"] != "closed_sessions" {
			t.Fatal(usage)
		}
	}
	for _, mode := range []string{"network", "anomalies"} {
		if report := run("", "diagnose", mode, "--window", "1h"); report["window"] != "1h" || report["warning_count"] != float64(1) {
			t.Fatal(report)
		}
	}
	summary := run("", "logs", "--level", "warn", "--source", "kernel", "--window", "1h", "--bucket", "5m")
	if summary["total"] != float64(1) {
		t.Fatal(summary)
	}
	path := filepath.Join(t.TempDir(), "source file.yaml")
	if err := os.WriteFile(path, []byte(strings.Replace(websiteFixture, "name: Work", "name: AI", 1)+"\n# private-value\n"), 0600); err != nil {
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
	if core != "" || runInstalled {
		d := run("", "doctor")
		if d["mixed_port"] != float64(49633) || run("", "diagnose", "service", "claude")["live_available"] != true {
			t.Fatal(d)
		}
		srv.proxies.SetClient(srv.kernel.Client())
		srv.proxies.PollOnce(t.Context())
		candidates := run("", "scenarios", "ai")["groups"].([]any)
		if len(candidates) != 1 || candidates[0].(map[string]any)["scenario_ready"] != false {
			t.Fatalf("DIRECT must not be marked ready: %+v", candidates)
		}
		run("", "kernel", "stop")
		check("start_kernel", 2)
	}
	if (core == "" && !runInstalled && k.reloadedCount != 1) || proxy.settings.Enabled {
		t.Fatal("unexpected kernel or proxy change")
	}
}
