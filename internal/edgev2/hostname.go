package edgev2

import (
	"net/netip"
	"regexp"
	"strings"
)

var dnsHostname = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)

// IsCanonicalDNSHostname checks the lower-case label grammar shared by the
// WorkerEndpoint and WorkerCustomDomain HTTPS outputs.
func IsCanonicalDNSHostname(hostname string) bool {
	return len(hostname) <= 253 && dnsHostname.MatchString(hostname)
}

// CanonicalCustomDomainHostname implements the WorkerCustomDomain input
// grammar and the Host's case and root-dot normalization.
func CanonicalCustomDomainHostname(hostname string) (string, bool) {
	if len(hostname) > 253 || strings.IndexFunc(hostname, func(r rune) bool { return r > 127 }) >= 0 {
		return "", false
	}
	hostname = strings.ToLower(strings.TrimSuffix(hostname, "."))
	if !IsCanonicalDNSHostname(hostname) || !strings.Contains(hostname, ".") {
		return "", false
	}
	if _, err := netip.ParseAddr(hostname); err == nil {
		return "", false
	}
	return hostname, true
}
