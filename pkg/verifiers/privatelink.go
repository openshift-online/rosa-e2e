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

// ExtractGetentAddresses parses the address column of `getent hosts` output
// (one "address canonical-name" pair per line), skipping unparseable lines.
func ExtractGetentAddresses(output string) []net.IP {
	var addresses []net.IP
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if ip := net.ParseIP(fields[0]); ip != nil {
			addresses = append(addresses, ip)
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
