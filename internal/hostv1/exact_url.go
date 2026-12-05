package hostv1

import (
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	dnsLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	// A numeric final label triggers IPv4 parsing in browser URL parsers.
	numericLabel = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-f]*)$`)
	exactPath    = regexp.MustCompile(`^[A-Za-z0-9._~!$&'()*+,;=:@%/-]*$`)
)

// ValidateExactURL checks an exact, case-sensitive protocol URL. HTTP loopback
// is only available for explicitly opted-in local endpoints. Form, Interface,
// Meter, and Payment Method identities always use HTTPS.
func ValidateExactURL(raw string, allowLoopback bool) error {
	_, err := parseExactURL(raw, allowLoopback, true)
	return err
}

func parseExactURL(raw string, allowLoopback, requirePath bool) (*url.URL, error) {
	invalid := errors.New("takoform v1: invalid exact URL")
	u, err := parseBrowserURL(raw, allowLoopback)
	if err != nil || strings.ContainsAny(raw, "?#") || !strings.HasPrefix(raw, u.Scheme+"://") {
		return nil, invalid
	}
	path := raw[len(u.Scheme)+3+len(u.Host):]
	if requirePath && path == "" || strings.Contains(path, "//") || !exactPath.MatchString(path) {
		return nil, invalid
	}
	// Encoded slashes and backslashes can be reinterpreted as path separators
	// by a proxy. Keep API roots unambiguous before appending credentialed routes.
	if !requirePath && (strings.ContainsAny(u.Path, "\\") ||
		strings.Contains(strings.ToLower(path), "%2f")) {
		return nil, invalid
	}
	if u.Scheme == "http" {
		if effectivePort(u) == "80" && u.Port() != "" {
			return nil, invalid
		}
		return u, nil
	}
	host := u.Hostname()
	if len(host) > 253 || strings.HasPrefix(u.Host, "[") {
		return nil, invalid
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !dnsLabel.MatchString(label) {
			return nil, invalid
		}
	}
	if numericLabel.MatchString(labels[len(labels)-1]) || effectivePort(u) == "443" && u.Port() != "" {
		return nil, invalid
	}
	return u, nil
}

func parseBrowserURL(raw string, allowLoopback bool) (*url.URL, error) {
	invalid := errors.New("takoform v1: invalid browser URL")
	if raw == "" || len(raw) > 2048 || !utf8.ValidString(raw) {
		return nil, invalid
	}
	for _, r := range raw {
		if r <= ' ' || r == 0x7f || r == '\\' {
			return nil, invalid
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil ||
		strings.HasSuffix(u.Host, ":") || !utf8.ValidString(u.Path) {
		return nil, invalid
	}
	// Brackets are reserved for IP literals. Go's URL parser permits arbitrary
	// bracketed hosts, which a browser would reject.
	if strings.HasPrefix(u.Host, "[") && !validIPv6(u.Hostname()) {
		return nil, invalid
	}
	if port := u.Port(); port != "" {
		if port[0] == '0' {
			return nil, invalid
		}
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return nil, invalid
		}
	}
	loopback := strings.EqualFold(u.Hostname(), "localhost") || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && (u.Scheme != "http" || !allowLoopback || !loopback) {
		return nil, invalid
	}
	for _, segment := range strings.Split(u.EscapedPath(), "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil || decoded == "." || decoded == ".." {
			return nil, invalid
		}
	}
	return u, nil
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		number, _ := strconv.ParseUint(port, 10, 16) // validated at URL ingress
		return strconv.FormatUint(number, 10)
	}
	if u.Scheme == "http" {
		return "80"
	}
	return "443"
}

func validIPv6(host string) bool {
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is6() && ip.Zone() == ""
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}
