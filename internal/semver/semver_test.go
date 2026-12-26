package semver

import "testing"

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
		ok   bool
	}{
		{"1.0.0", "1.0.0", 0, true},
		{"V1.0.0-alpha.000+test.42", "v1.0.0-alpha.0", 0, true},
		{"1.0.0-001abc", "1.0.0-1abc", -1, true},
		{"1.0.0", "1.2.3-rc.", 0, false},
		{"v1.0", "1.0.0", 0, false},
		{"v1.2.3+build.1", "1.2.3+build.9", 0, true},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1, true},
		{"1.0.0-alpha.1", "1.0.0-alpha.beta", -1, true},
		{"1.0.0-alpha.2", "1.0.0-alpha.10", -1, true},
		{"1.0.0-1", "1.0.0-alpha", -1, true},
		{"1.0.0-alpha.999999999999999999999999", "1.0.0-alpha.10", 1, true},
		{"1.0.0-beta", "1.0.0-beta.2", -1, true},
		{"1.0.0-beta.2", "1.0.0-beta.11", -1, true},
		{"1.0.0-beta.11", "1.0.0-rc.1", -1, true},
		{"1.0.0-rc.1", "1.0.0", -1, true},
		{"1.2.0", "1.10.0", -1, true},
		{"1.0.0-001", "1.0.0-1", 0, true},
		{"9999999999999999999999999.0.0", "1.0.0", 0, false},
		{"1.0.0-", "1.0.0", 0, false},
		{"1.0.0-alpha..1", "1.0.0", 0, false},
	}
	for _, tc := range cases {
		got, err := Compare(tc.a, tc.b)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("Compare(%q, %q) = (%d, %v), want %d valid=%v", tc.a, tc.b, got, err, tc.want, tc.ok)
		}
	}
}
