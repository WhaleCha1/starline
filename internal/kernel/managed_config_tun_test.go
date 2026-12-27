package kernel

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestManagedConfigDisablesInheritedTUN(t *testing.T) {
	for name, raw := range map[string]string{
		"legacy boolean": "tun: {enable: yes, stack: mixed}",
		"aliased keys":   "keys: [&section tun, &flag enable]\n*section: {*flag: true, stack: mixed}",
		"scalar alias":   "dns: {enable: &enabled true}\ntun: {enable: *enabled, stack: mixed}",
		"mapping alias":  "source: &opts {enable: true, stack: mixed}\ntun: *opts",
		"nested merge":   "source: &opts {enable: true, stack: mixed}\ntun: {<<: *opts}",
		"root merge":     "source: &base {tun: {enable: true, stack: mixed}}\n<<: *base",
	} {
		t.Run(name, func(t *testing.T) {
			out, err := prepareActiveConfigYAML([]byte(raw), 9090, 7897, "test")
			if err != nil {
				t.Fatal(err)
			}
			var sections struct {
				TUN    map[string]any `yaml:"tun"`
				DNS    map[string]any `yaml:"dns"`
				Source map[string]any `yaml:"source"`
			}
			if err := yaml.Unmarshal(out, &sections); err != nil {
				t.Fatal(err)
			}
			if sections.TUN["enable"] != false || sections.TUN["stack"] != "mixed" {
				t.Fatalf("unexpected managed TUN settings: %v", sections.TUN)
			}
			if sections.DNS["enable"] == false || sections.Source["enable"] == false {
				t.Fatal("changed unrelated alias target")
			}
		})
	}
}
