package verifiers

import (
	"net"
	"testing"
)

func TestExtractGetentAddresses(t *testing.T) {
	// getent ahosts output: one "address socket-type" pair per line, every
	// address of the answer repeated per socket type (the probe deduplicates
	// with sort -u, but the parser must not depend on that).
	output := `10.0.151.244    STREAM
10.0.151.244    DGRAM
172.30.0.10     STREAM
not-an-ip       garbage
fd00::1         STREAM
52.94.236.248   STREAM
`
	addresses := ExtractGetentAddresses(output)
	if len(addresses) != 5 {
		t.Fatalf("expected 5 addresses, got %d (%v)", len(addresses), addresses)
	}
	if addresses[0].String() != "10.0.151.244" {
		t.Errorf("first address: got %s, want 10.0.151.244", addresses[0])
	}
	if addresses[4].String() != "52.94.236.248" {
		t.Errorf("last address: got %s, want 52.94.236.248 (every answer must be enumerated)", addresses[4])
	}
}

func TestExtractGetentAddressesMultiAnswerClassification(t *testing.T) {
	// A hostname answering with both a private and a public address must not
	// classify as private — this is exactly what getent ahosts (which
	// enumerates the complete answer, unlike musl's getent hosts) surfaces.
	output := "10.0.0.1 STREAM\n10.0.0.1 DGRAM\n52.94.236.248 STREAM\n"
	if AllPrivateIPv4(ExtractGetentAddresses(output)) {
		t.Fatal("a mixed private/public answer must not classify as private")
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
