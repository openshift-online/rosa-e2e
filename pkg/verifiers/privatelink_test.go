package verifiers

import (
	"net"
	"testing"
)

func TestExtractGetentAddresses(t *testing.T) {
	output := `10.0.151.244    api.j3x4l.s3.devshift.org
172.30.0.10     kubernetes.default.svc.cluster.local
not-an-ip       garbage
fd00::1         ipv6.example
10.0.0.5 52.94.236.248  multi-address.example
`
	addresses := ExtractGetentAddresses(output)
	if len(addresses) != 5 {
		t.Fatalf("expected 5 addresses, got %d (%v)", len(addresses), addresses)
	}
	if addresses[0].String() != "10.0.151.244" {
		t.Errorf("first address: got %s, want 10.0.151.244", addresses[0])
	}
	if addresses[4].String() != "52.94.236.248" {
		t.Errorf("last address: got %s, want 52.94.236.248 (every field of a multi-address line must be parsed)", addresses[4])
	}
}

func TestExtractGetentAddressesMultiAddressLineClassification(t *testing.T) {
	// The probe emits one token per line, but a multi-address getent line must
	// not let a public address hide behind a private one.
	output := "10.0.0.1 52.94.236.248 api.example\n"
	if AllPrivateIPv4(ExtractGetentAddresses(output)) {
		t.Fatal("a mixed private/public line must not classify as private")
	}
}

func TestAllPrivateIPv4(t *testing.T) {
	cases := []struct {
		name    string
		ips     []string
		private bool
	}{
		{"all rfc1918", []string{"10.0.0.1", "172.16.0.1", "192.168.1.1"}, true},
		{"single private", []string{"10.0.151.244"}, true},
		{"mixed with public", []string{"10.0.0.1", "52.94.236.248"}, false},
		{"all public", []string{"52.94.236.248"}, false},
		{"empty", []string{}, false},
		{"ipv6 private", []string{"fd00::1"}, false}, // not IPv4
	}
	for _, tc := range cases {
		var ips []net.IP
		for _, s := range tc.ips {
			ips = append(ips, net.ParseIP(s))
		}
		if got := AllPrivateIPv4(ips); got != tc.private {
			t.Errorf("%s: got %t, want %t", tc.name, got, tc.private)
		}
	}
}
