package edgev1

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

var (
	dnsLabel          = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	dnsInput          = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
	ipv4NumericEnding = regexp.MustCompile(`^(?:[0-9]+|0x[0-9a-f]*)$`)
	// Match the URL parser's non-strict domain-to-ASCII processing. The
	// Edge Form applies its own DNS label and length limits afterwards.
	urlIDNA = idna.New(idna.MapForLookup(), idna.StrictDomainName(false),
		idna.CheckHyphens(false), idna.BidiRule())
)

// CanonicalCustomDomainHostname validates an ASCII DNS name and returns
// its lower-case form without a root dot.
func CanonicalCustomDomainHostname(input string) (string, bool) {
	if !dnsInput.MatchString(input) {
		return "", false
	}
	name := strings.ToLower(strings.TrimSuffix(input, "."))
	if !validDNSName(name) || isURLIPv4Spelling(name) {
		return "", false
	}
	if _, err := urlIDNA.ToASCII(name); err != nil {
		return "", false
	}
	return name, true
}

func validDNSName(name string) bool {
	if len(name) > 253 || !strings.Contains(name, ".") {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func publicFetchHost(input string) bool {
	name, err := urlIDNA.ToASCII(input)
	name = strings.TrimSuffix(name, ".")
	if err != nil || !validDNSName(name) {
		return false
	}
	if isURLIPv4Spelling(name) {
		return false
	}
	for _, suffix := range []string{"localhost", "local", "internal", "localdomain", "lan", "home.arpa"} {
		if name == suffix || strings.HasSuffix(name, "."+suffix) {
			return false
		}
	}
	return true
}

// isURLIPv4Spelling rejects hostnames that URL parsers interpret as IPv4,
// including abbreviated, octal, hexadecimal, and single-integer forms.
func isURLIPv4Spelling(name string) bool {
	lastLabel := name[strings.LastIndexByte(name, '.')+1:]
	return ipv4NumericEnding.MatchString(lastLabel)
}

// validArtifactURL validates the authority as a public HTTPS origin. The
// caller preserves the exact input URL, including its path and spelling.
func validArtifactURL(input string) bool {
	const prefix = "https://"
	if len(input) < len(prefix) || !strings.EqualFold(input[:len(prefix)], prefix) || strings.ContainsAny(input, "?#\\") {
		return false
	}
	for i := 0; i < len(input); i++ {
		if input[i] < '!' || input[i] > '~' {
			return false
		}
	}
	authority, _, _ := strings.Cut(input[len(prefix):], "/")
	if authority == "" || strings.Contains(authority, "@") {
		return false
	}
	host, port, _ := strings.Cut(authority, ":")
	if port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	decodedHost, err := url.PathUnescape(host)
	return err == nil && utf8.ValidString(decodedHost) && publicFetchHost(decodedHost)
}
