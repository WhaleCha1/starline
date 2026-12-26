package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"starline/internal/kernel"
	"starline/internal/netguard"
	"starline/internal/profile"
	"starline/internal/store"
)

type failingReloadKernel struct {
	kernel.ExternalMihomoAdapter
	reloadErr error
}

func (k *failingReloadKernel) Capabilities() kernel.Capabilities {
	return kernel.Capabilities{ReloadConfig: true}
}

func (k *failingReloadKernel) Status(context.Context) (kernel.Status, error) {
	return kernel.Status{State: kernel.StateRunning, Connected: true}, nil
}

func (k *failingReloadKernel) ReloadConfig(context.Context, string) error {
	return k.reloadErr
}

func (k *failingReloadKernel) ActiveConfigPath() string { return "" }
func (k *failingReloadKernel) LastGoodPath() string     { return "" }
func (k *failingReloadKernel) MixedPort() int           { return 0 }

func TestIsMaliciousImportPathHardened(t *testing.T) {
	bad := []string{
		"CON .yaml",
		"NUL ",
		"PRN.txt.",
		"file.yaml:stream",
		`C:\Users\me\file.yaml:ads`,
		`\\.\pipe\foo`,
	}
	for _, p := range bad {
		if !isMaliciousImportPath(p) {
			t.Errorf("expected isMaliciousImportPath(%q) = true", p)
		}
	}
	if isMaliciousImportPath(`C:\Users\me\profiles`) {
		t.Error("expected valid Windows absolute dir to be allowed")
	}
}

func TestValidateUserRuleLinesAndSigCompound(t *testing.T) {
	if _, err := validateUserRuleLines([]string{"AND,((DOMAIN,a.com)),"}); err == nil {
		t.Fatal("expected malformed compound rule with empty target to fail")
	}
	if _, err := validateUserRuleLines([]string{"AND,((DOMAIN,a.com)),DIRECT,EXTRA"}); err == nil {
		t.Fatal("expected malformed compound rule with extra target to fail")
	}
	cleaned, err := validateUserRuleLines([]string{"AND,((NETWORK,UDP),(DST-PORT,443)),REJECT,no-resolve"})
	if err != nil || len(cleaned) != 1 {
		t.Fatalf("expected valid compound rule, got %v err=%v", cleaned, err)
	}
	sig, ok := parseRuleSig(cleaned[0])
	if !ok || sig.ruleType != "AND" || sig.proxy != "REJECT" || sig.payload != "((network,udp),(dst-port,443))" {
		t.Fatalf("unexpected compound ruleSig: %+v ok=%v", sig, ok)
	}
}

func TestCompileProfileUsesServerMihomoURL(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := NewServerWithDeps(Deps{
		Store:     st,
		MihomoURL: "http://127.0.0.1:9098",
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return b, nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return b, nil }

	rec := store.ProfileRecord{
		ID:             "p1",
		Name:           "NonDefaultPort",
		Kind:           store.ProfileKindLocal,
		ContentYAMLEnc: []byte("mixed-port: 7890\nproxies:\n  - {name: N1, type: ss, server: 1.2.3.4, port: 443}\n"),
	}
	res, err := srv.compileProfileWithGlobalRules(context.Background(), rec, store.ProfileOverrideRecord{}, nil)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	if !strings.Contains(string(res.YAML), "external-controller: 127.0.0.1:9098") {
		t.Fatalf("expected external-controller 127.0.0.1:9098 in compiled YAML, got:\n%s", string(res.YAML))
	}
}

func TestRefreshAndOverrideReloadFailurePreserveDBAndETag(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Spin up a local subscription server returning 304 or new YAML.
	mode := "v2"
	subSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == "304" {
			w.Header().Set("Subscription-Userinfo", "upload=10; download=20; total=100")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v2"`)
		_, _ = w.Write([]byte("mixed-port: 7890\nproxies:\n  - {name: N2, type: ss, server: 1.2.3.4, port: 443}\n"))
	}))
	defer subSrv.Close()

	fetcher := profile.NewFetcher(netguard.Options{AllowLoopbackForTest: true}, 1<<20)
	fk := &failingReloadKernel{reloadErr: errors.New("mihomo rejected candidate")}
	srv := NewServerWithDeps(Deps{
		Store:     st,
		Kernel:    fk,
		Fetcher:   fetcher,
		ConfigDir: filepath.Join(dir, "cfg"),
		Options:   ServerOptions{AuthToken: "tok"},
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return b, nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return b, nil }

	oldTS := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	origYAML := []byte("mixed-port: 7890\nproxies:\n  - {name: N1, type: ss, server: 1.2.3.4, port: 443}\n")
	if err := st.UpsertProfile(context.Background(), store.ProfileRecord{
		ID:                "p-act",
		Name:              "Act",
		Kind:              store.ProfileKindRemote,
		URLEnc:            []byte(subSrv.URL),
		ETag:              `"v1"`,
		LastUpdatedAt:     oldTS,
		Active:            true,
		ContentYAMLEnc:    origYAML,
		UpdateIntervalMin: 60,
	}); err != nil {
		t.Fatal(err)
	}

	doPost := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "127.0.0.1:9099"
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Failing reload on manual refresh preserves v1 YAML/ETag and returns non-2xx.
	rFail := doPost(http.MethodPost, "/api/profiles/p-act/refresh", "{}")
	if rFail.Code == http.StatusOK {
		t.Fatalf("expected non-200 on failed active refresh reload, got 200: %s", rFail.Body.String())
	}
	gotProf, err := st.GetProfile(context.Background(), "p-act")
	if err != nil {
		t.Fatal(err)
	}
	if string(gotProf.ContentYAMLEnc) != string(origYAML) || gotProf.ETag != `"v1"` {
		t.Fatalf("DB poisoned after failed refresh: etag=%q yaml=%q", gotProf.ETag, string(gotProf.ContentYAMLEnc))
	}

	// 2. 304 updates LastUpdatedAt and userinfo while clearing LastError.
	mode = "304"
	r304 := doPost(http.MethodPost, "/api/profiles/p-act/refresh", "{}")
	if r304.Code != http.StatusOK {
		t.Fatalf("expected 200 on 304 refresh, got %d: %s", r304.Code, r304.Body.String())
	}
	gotProf, _ = st.GetProfile(context.Background(), "p-act")
	if gotProf.LastError != "" || gotProf.TotalBytes != 100 || !gotProf.LastUpdatedAt.After(oldTS) {
		t.Fatalf("expected 304 to update metadata & clear LastError, got %+v", gotProf)
	}

	// 3. Failing reload on PUT /overrides with apply=true must NOT insert a phantom override row.
	ovResp := doPost(http.MethodPut, "/api/profiles/p-act/overrides", `{"preset":"long_conn","apply":true}`)
	if ovResp.Code == http.StatusOK {
		t.Fatalf("expected non-200 on failed override reload, got 200: %s", ovResp.Body.String())
	}
	if _, err := st.GetProfileOverride(context.Background(), "p-act"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected no override row after failed apply, got err=%v", err)
	}

	// Verify response JSON carries error field.
	var errPayload map[string]any
	if err := json.Unmarshal(ovResp.Body.Bytes(), &errPayload); err != nil || errPayload["error"] == "" {
		t.Fatalf("expected structured error payload, got %s", ovResp.Body.String())
	}
}
