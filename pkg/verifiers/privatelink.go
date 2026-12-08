package verifiers

import (
	"net"
	"strings"
)

// PrivateLink row of the ROSAENG-308 provision x validate matrix (ROSAENG-63350):
// on HCP the PrivateLink posture is a private API endpoint plus a private
// default ingress; the specs assert, from inside the cluster, that both the
// API server and the ingress are reachable through private DNS on private
// addresses, and from the management cluster that the AVO VpcEndpoints are
// Available.

// ExtractGetentAddresses parses every whitespace-separated address token of
// `getent hosts` output (the probe emits one token per line, but getent
// itself may put several addresses on one line), skipping unparseable tokens.
func ExtractGetentAddresses(output string) []net.IP {
	var addresses []net.IP
	for line := range strings.SplitSeq(output, "\n") {
		for field := range strings.FieldsSeq(line) {
			if ip := net.ParseIP(field); ip != nil {
				addresses = append(addresses, ip)
			}
		}
	}
	return addresses
}

// AllPrivateIPv4 reports whether at least one address is present and every
// address is a private (RFC 1918 or otherwise non-routable) IPv4 address.
func AllPrivateIPv4(addresses []net.IP) bool {
	if len(addresses) == 0 {
		return false
	}
	for _, ip := range addresses {
		if ip.To4() == nil || !ip.IsPrivate() {
			return false
		}
	}
	return true
}
