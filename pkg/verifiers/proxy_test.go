package verifiers

import (
	"net"
	"testing"
)

func TestExtractEgressIP(t *testing.T) {
	cases := []struct {
		name    string
		output  string
		want    string
		wantNil bool
	}{
		{"bare ipv4", "52.94.236.248\n", "52.94.236.248", false},
		{"bare ipv6", "2600:1f18:64e3::1\n", "2600:1f18:64e3::1", false},
		{"whitespace", "  52.94.236.248  ", "52.94.236.248", false},
		{"garbage", "not an ip", "", true},
		{"empty", "", "", true},
		{"html body", "<html>blocked</html>", "", true},
	}
	for _, tc := range cases {
		ip := ExtractEgressIP(tc.output)
		if tc.wantNil {
			if ip != nil {
				t.Errorf("%s: expected nil, got %s", tc.name, ip)
			}
			continue
		}
		if ip == nil || ip.String() != tc.want {
			t.Errorf("%s: got %v, want %s", tc.name, ip, tc.want)
		}
	}
}

func TestSameAddressFamily(t *testing.T) {
	v4a, v4b := net.ParseIP("52.94.236.248"), net.ParseIP("10.0.0.1")
	v6 := net.ParseIP("2600:1f18:64e3::1")
	if !SameAddressFamily(v4a, v4b) {
		t.Error("two IPv4 addresses must be the same family")
	}
	if SameAddressFamily(v4a, v6) {
		t.Error("IPv4 and IPv6 must not be the same family")
	}
	if !SameAddressFamily(v6, v6) {
		t.Error("an address must be its own family")
	}
}
