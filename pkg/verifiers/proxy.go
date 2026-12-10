package verifiers

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"net"
	"strings"
)

// Proxy row of the ROSAENG-308 provision x validate matrix (ROSAENG-63352):
// the cluster is provisioned with http_proxy/https_proxy pointing at a squid
// proxy (the CI bastion), so all cluster egress — image pulls, builds,
// workload traffic — routes through the proxy. The specs assert the
// configuration via the OCM API and the routing itself: a pod inside the
// cluster asking an external IP-echo service must report the bastion's public
// address, not the cluster's own NAT egress.

// ExtractEgressIP parses the response of an IP-echo service (a bare IPv4 or
// IPv6 address, optionally surrounded by whitespace).
func ExtractEgressIP(output string) net.IP {
	return net.ParseIP(strings.TrimSpace(output))
}

// SameAddressFamily reports whether both IPs are IPv4 or both are IPv6.
func SameAddressFamily(a, b net.IP) bool {
	return (a.To4() != nil) == (b.To4() != nil)
}

// CertFingerprint parses a PEM bundle and returns the SHA-256 fingerprint of
// its first certificate (bare lower-case hex; openssl -fingerprint output is
// upper-case hex with colons and must be normalized by the caller).
func CertFingerprint(pemBundle string) (string, error) {
	block, _ := pem.Decode([]byte(pemBundle))
	if block == nil || block.Type != "CERTIFICATE" {
		return "", fmt.Errorf("no PEM certificate block found")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("parsing certificate: %w", err)
	}
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:]), nil
}

// NormalizeFingerprint folds an openssl-style fingerprint (upper-case hex,
// colon-separated) to the bare lower-case hex CertFingerprint returns.
func NormalizeFingerprint(fingerprint string) string {
	return strings.ToLower(strings.ReplaceAll(fingerprint, ":", ""))
}
