package compiler

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func FuzzCompileSafe(f *testing.F) {
	f.Add(
		[]byte("mixed-port: 7897\nproxies:\n  - name: US-1\n    type: ss\n    server: 198.51.100.1\n    port: 443\nproxy-groups:\n  - name: Proxy\n    type: select\n    proxies: [US-1]\nrules:\n  - MATCH,Proxy\n"),
		[]byte("log-level: info\n"),
		"2x",
		PresetBalanced,
	)
	f.Add(
		[]byte("a: &a [x, x]\nb: &b [*a, *a]\nc: &c [*b, *b]\n"),
		[]byte("prepend-rules:\n  - DOMAIN,a.example,DIRECT\n"),
		"[unclosed(",
		PresetLongConn,
	)
	f.Add([]byte(""), []byte(""), "", "invalid")
	f.Add([]byte("[]"), []byte("rules: []\n"), ".*", PresetBalanced)

	f.Fuzz(func(t *testing.T, baseYAML, customYAML []byte, extraExclude, preset string) {
		if len(baseYAML) > 64<<10 || len(customYAML) > 32<<10 || len(extraExclude) > 256 {
			return
		}
		res, err := Compile(baseYAML, Options{
			Preset:     preset,
			CustomYAML: customYAML,
			Patch: TypedPatch{
				ExtraExclude: []string{extraExclude},
			},
		})
		if err != nil {
			return
		}
		var doc map[string]any
		if uerr := yaml.Unmarshal(res.YAML, &doc); uerr != nil {
			t.Fatalf("Compile succeeded but emitted invalid YAML: %v\n%s", uerr, string(res.YAML))
		}
	})
}
