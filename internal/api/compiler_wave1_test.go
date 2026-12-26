package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestWave2ProfilesAndOfflineRollback(t *testing.T) {
	// 1. controllerAddrFromURL strips query and fragment.
	if got := controllerAddrFromURL("http://127.0.0.1:9098?foo=bar#baz"); got != "127.0.0.1:9098" {
		t.Fatalf("controllerAddrFromURL = %q, want 127.0.0.1:9098", got)
	}

	// 2. globalRulesSaveErrorStatus distinguishes ErrInvalidGlobalRule (400) vs DB/internal (500).
	if st := globalRulesSaveErrorStatus(fmt.Errorf("%w: count 9999 exceeds maximum 1000", store.ErrInvalidGlobalRule)); st != http.StatusBadRequest {
		t.Fatalf("expected 400 for ErrInvalidGlobalRule, got %d", st)
	}
	if st := globalRulesSaveErrorStatus(errors.New("global rule: unexpected db error")); st != http.StatusInternalServerError {
		t.Fatalf("expected 500 for non-sentinel error, got %d", st)
	}
	if st := globalRulesSaveErrorStatus(errors.New("save global rules: database is locked")); st != http.StatusInternalServerError {
		t.Fatalf("expected 500 for DB error, got %d", st)
	}

	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfgDir := filepath.Join(dir, "cfg")
	sched := profile.NewScheduler(profile.SchedulerOptions{Store: st})
	srv := NewServerWithDeps(Deps{
		Store:            st,
		ConfigDir:        cfgDir,
		ProfileScheduler: sched,
		Options:          ServerOptions{AuthToken: "tok"},
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return b, nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return b, nil }

	// 3. Offline active.yaml rollback removes newly created file when !hadPrev and commit fails.
	_, code, appErr := srv.applyCompiledYAMLWithCommit(context.Background(), []byte("mixed-port: 7890\n"), func(context.Context) error {
		return errors.New("db commit boom")
	})
	if appErr == nil || code != http.StatusInternalServerError {
		t.Fatalf("expected 500 commit error, got code=%d err=%v", code, appErr)
	}
	if _, statErr := os.Stat(filepath.Join(cfgDir, "active.yaml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected uncommitted active.yaml removed when !hadPrev, statErr=%v", statErr)
	}

	// 4. Refresh returns 409 with code=refresh_in_progress when profile lock is held.
	if err := st.UpsertProfile(context.Background(), store.ProfileRecord{
		ID:     "p-busy",
		Name:   "Busy",
		Kind:   store.ProfileKindRemote,
		URLEnc: []byte("https://example.com/sub"),
	}); err != nil {
		t.Fatal(err)
	}
	unlock := sched.LockProfile("p-busy")
	defer unlock()
	req := httptest.NewRequest(http.MethodPost, "/api/profiles/p-busy/refresh", strings.NewReader("{}"))
	req.Host = "127.0.0.1:9099"
	req.Header.Set("Authorization", "Bearer tok")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	var busyBody map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &busyBody); err != nil || busyBody["code"] != "refresh_in_progress" {
		t.Fatalf("expected code=refresh_in_progress, got %s", rec.Body.String())
	}

	// 5. Multi-profile Clash directory import reports ImportedCount=1 and skipped warning.
	importDir := filepath.Join(dir, "clash-multi")
	if err := os.MkdirAll(importDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sample := []byte("proxies:\n  - {name: N1, type: ss, server: 1.2.3.4, port: 443}\n")
	if err := os.WriteFile(filepath.Join(importDir, "a.yaml"), sample, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(importDir, "b.yaml"), sample, 0o600); err != nil {
		t.Fatal(err)
	}
	impBody, _ := json.Marshal(map[string]any{"path": importDir})
	impReq := httptest.NewRequest(http.MethodPost, "/api/profiles/import-clash", strings.NewReader(string(impBody)))
	impReq.Host = "127.0.0.1:9099"
	impReq.Header.Set("Authorization", "Bearer tok")
	impReq.Header.Set("Content-Type", "application/json")
	impRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on import-clash, got %d: %s", impRec.Code, impRec.Body.String())
	}
	var impResp ImportClashResponse
	if err := json.Unmarshal(impRec.Body.Bytes(), &impResp); err != nil {
		t.Fatal(err)
	}
	if impResp.ImportedCount != 1 {
		t.Fatalf("expected ImportedCount=1, got %d", impResp.ImportedCount)
	}
	hasSkipWarn := false
	for _, w := range impResp.Warnings {
		if strings.Contains(w, "skipped 1 additional profile") {
			hasSkipWarn = true
			break
		}
	}
	if !hasSkipWarn {
		t.Fatalf("expected skipped-profile warning, got %v", impResp.Warnings)
	}
}

func TestCreateProfileInheritsDefaultUpdateIntervalMin(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := DefaultAutomationConfig()
	cfg.DefaultUpdateIntervalMin = 360
	if err := saveAutomationConfig(context.Background(), st, cfg); err != nil {
		t.Fatal(err)
	}

	srv := NewServerWithDeps(Deps{
		Store:   st,
		Options: ServerOptions{AuthToken: "tok"},
	})
	srv.protectFn = func(b []byte) ([]byte, error) { return b, nil }
	srv.unprotectFn = func(b []byte) ([]byte, error) { return b, nil }

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/profiles", strings.NewReader(body))
		req.Host = "127.0.0.1:9099"
		req.Header.Set("Authorization", "Bearer tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}

	// 1. Omitted update_interval_min on remote profile inherits 360.
	rInherit := post(`{"name":"Auto","kind":"remote","url":"https://example.com/sub","fetch_now":false}`)
	if rInherit.Code != http.StatusCreated {
		t.Fatalf("inherit create status=%d body=%s", rInherit.Code, rInherit.Body.String())
	}
	var pInherit ProfileDTO
	if err := json.Unmarshal(rInherit.Body.Bytes(), &pInherit); err != nil {
		t.Fatal(err)
	}
	if pInherit.UpdateIntervalMin != 360 {
		t.Fatalf("expected inherited UpdateIntervalMin=360, got %d", pInherit.UpdateIntervalMin)
	}

	// 2. Explicit 0 on remote profile stays manual-only.
	rManual := post(`{"name":"Manual","kind":"remote","url":"https://example.com/sub2","update_interval_min":0,"fetch_now":false}`)
	if rManual.Code != http.StatusCreated {
		t.Fatalf("manual create status=%d body=%s", rManual.Code, rManual.Body.String())
	}
	var pManual ProfileDTO
	if err := json.Unmarshal(rManual.Body.Bytes(), &pManual); err != nil {
		t.Fatal(err)
	}
	if pManual.UpdateIntervalMin != 0 {
		t.Fatalf("expected explicit manual UpdateIntervalMin=0, got %d", pManual.UpdateIntervalMin)
	}

	// 3. Negative interval rejected with 400.
	rNeg := post(`{"name":"Neg","kind":"remote","url":"https://example.com/sub3","update_interval_min":-5,"fetch_now":false}`)
	if rNeg.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative interval, got %d", rNeg.Code)
	}

	// 4. Local profile omitting update_interval_min stays 0.
	rLocal := post(`{"name":"Loc","kind":"local","content_yaml":"mixed-port: 7890\n"}`)
	if rLocal.Code != http.StatusCreated {
		t.Fatalf("local create status=%d body=%s", rLocal.Code, rLocal.Body.String())
	}
	var pLocal ProfileDTO
	if err := json.Unmarshal(rLocal.Body.Bytes(), &pLocal); err != nil {
		t.Fatal(err)
	}
	if pLocal.UpdateIntervalMin != 0 {
		t.Fatalf("expected local UpdateIntervalMin=0, got %d", pLocal.UpdateIntervalMin)
	}
}
