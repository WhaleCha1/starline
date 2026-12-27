package compiler

import (
	"slices"
	"strings"
	"testing"
)

func TestProcessAssignmentAllowsDeliberateHostPriority(t *testing.T) {
	got, err := Compile([]byte(websiteBase), Options{
		Websites:  map[string]string{"site.example.org": "Work"},
		Processes: map[string]string{"test.exe": "Other"},
	})
	if err != nil || strings.Contains(strings.Join(got.Warnings, " "), "may take precedence over process routing") {
		t.Fatalf("unexpected warning for deliberate priority: %v %v", err, got.Warnings)
	}
}

func TestProcessRuleOrder(t *testing.T) {
	caller := []string{"DOMAIN,profile.example.net,DIRECT", "untouched"}
	var preview Preview
	opts := Options{
		GlobalPrependRules: []string{"PROCESS-NAME,unrelated.exe,DIRECT"},
		Patch:              TypedPatch{PrependRules: caller[:1]},
		Websites:           map[string]string{"site.example.org": "Work"},
		Processes:          map[string]string{"z.exe": "Work", "a.exe": "Other"},
		Preview:            &preview,
	}
	got, err := Compile([]byte("find-process-mode: strict\n"+websiteBase), opts)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"PROCESS-NAME,unrelated.exe,DIRECT", caller[0], "DOMAIN,site.example.org,Work",
		"PROCESS-NAME,a.exe,Other", "PROCESS-NAME,z.exe,Work",
		"DOMAIN-SUFFIX,example.org,DIRECT", "MATCH,DIRECT",
	}
	if !slices.Equal(asStringSlice(preview.Rules), want) || caller[1] != "untouched" {
		t.Fatalf("unexpected order or caller mutated: %v, %v", preview.Rules, caller)
	}
	if !strings.Contains(string(got.YAML), "find-process-mode: strict") ||
		!strings.Contains(strings.Join(got.Warnings, " "), "may take precedence over process routing") {
		t.Fatalf("process mode changed or precedence warning missing: %v", got.Warnings)
	}
}

func TestProcessRefreshAndConflicts(t *testing.T) {
	for _, tc := range []struct{ name, process, group, global, custom, message string }{
		{"missing on refresh", "demo.exe", "Removed", "", "", "missing"},
		{"leaf not group", "demo.exe", "SameName", "", "", "missing"},
		{"builtin", "demo.exe", "DIRECT", "", "", "invalid"},
		{"empty", "", "Work", "", "", "invalid"},
		{"noncanonical", "Demo.exe", "Work", "", "", "invalid"},
		{"path", "C:\\private\\demo.exe", "Work", "", "", "invalid"},
		{"injection", "demo.exe,private.exe", "Work", "", "", "invalid"},
		{"name shadow", "demo.exe", "Work", "process-name,DEMO.EXE,private", "", "conflicts"},
		{"catchall", "demo.exe", "Work", "MATCH,private", "", "conflicts"},
		{"custom shadow", "demo.exe", "Work", "", "prepend-rules: ['PROCESS-NAME,demo.exe,private']", "conflicts"},
		{"replace", "demo.exe", "Work", "", "rules: ['MATCH,private']", "replaces"},
		{"disabled", "demo.exe", "Work", "", "find-process-mode: OFF", "find-process-mode"},
		{"never", "demo.exe", "Work", "", "find-process-mode: never", "find-process-mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Compile([]byte(websiteBase), Options{Processes: map[string]string{tc.process: tc.group},
				GlobalPrependRules: []string{tc.global}, CustomYAML: []byte(tc.custom)})
			if err == nil || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), "private") {
				t.Fatalf("expected sanitized %q; got %v", tc.message, err)
			}
		})
	}
}

func TestProcessModeNotForced(t *testing.T) {
	base := []byte("find-process-mode: off\n" + websiteBase)
	if _, err := Compile(base, Options{Websites: map[string]string{"example.org": "Work"}}); err != nil {
		t.Fatal(err)
	}
	opts := Options{Processes: map[string]string{"demo.exe": "Work"}}
	if _, err := Compile(base, opts); err == nil || !strings.Contains(err.Error(), "find-process-mode") {
		t.Fatal(err)
	}
	got, err := Compile([]byte(websiteBase), opts)
	if err != nil || strings.Contains(string(got.YAML), "find-process-mode") {
		t.Fatal("missing mode must stay unset", err)
	}
}
