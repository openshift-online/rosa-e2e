package verifiers

import (
	"net"
	"strings"
)

// Proxy row of the ROSAENG-308 provision x validate matrix (ROSAENG-63352):
// the cluster is provisioned with http_proxy/https_proxy pointing at a bastion
// host running squid, so all cluster egress (image pulls, builds, workload
// traffic) routes through the proxy. The specs assert the configuration via
// the OCM API and the routing itself: a pod inside the cluster asking an
// external IP-echo service must report the bastion's public address, not the
// cluster's own NAT egress.

// ExtractEgressIP parses the response of an IP-echo service (a bare IPv4 or
// IPv6 address, optionally surrounded by whitespace).
func ExtractEgressIP(output string) net.IP {
	return net.ParseIP(strings.TrimSpace(output))
}

// SameAddressFamily reports whether both IPs are IPv4 or both are IPv6.
func SameAddressFamily(a, b net.IP) bool {
	return (a.To4() != nil) == (b.To4() != nil)
}
