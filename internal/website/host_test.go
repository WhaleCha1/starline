package website

import (
	"strings"
	"testing"
)

func TestValidHost(t *testing.T) {
	label := strings.Repeat("a", 63)
	longest := strings.Repeat(label+".", 3) + strings.Repeat("b", 61)
	for _, host := range []string{"api.example.com", "xn--fsq.example", "0-1.2a", longest} {
		if !ValidHost(host) {
			t.Errorf("rejected %q", host)
		}
	}
	for _, host := range []string{"", ".", ".example", "test.", "a..b", "localhost", "a.test.", "a.test:443",
		"foo@bar.test", "https://bar.test", "foo.bar/test", "foo.bar?api", "foo.bar#tag", "foo.bar\n",
		"*.example", "a.-test", "-a.test", "a-.test", "a.test-", "a.1-2", "a.123", "127.0.0.1",
		"::1", "127.0xff", "0x7f.0x1", "FOO.TEST", "é.test", "a_b.test", label + "b.test", longest + "b"} {
		if ValidHost(host) {
			t.Errorf("accepted %q", host)
		}
	}
}
