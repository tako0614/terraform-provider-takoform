package edgev1

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	containerImagePattern   = regexp.MustCompile(`^([a-z0-9.-]+)(?::([1-9][0-9]{0,4}))?/([a-z0-9._/-]+)(?::([A-Za-z0-9_][A-Za-z0-9_.-]{0,127}))?@sha256:([a-f0-9]{64})$`)
	containerRepositoryPart = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*$`)
	containerEnvName        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	containerHealthPart     = regexp.MustCompile(`^(?:[A-Za-z0-9._~!$&'()*+,;=:@-]|%[a-fA-F0-9]{2})+$`)
	containerRevision       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// normalizeContainerSpec returns the canonical JSON-shaped Container spec.
func normalizeContainerSpec(spec map[string]any) (map[string]any, error) {
	if err := only(spec, "image", "httpPort", "healthPath", "workloadRevision", "environment", "requiredSensitiveVars", "outboundInternet"); err != nil {
		return nil, err
	}

	image, err := stringValue(spec["image"], 1, 512, "image")
	if err != nil || !validContainerImage(image) {
		return nil, errors.New("image must be a digest-pinned OCI reference with an explicit registry")
	}
	port, err := integer(spec["httpPort"], 1, 65535, "httpPort")
	if err != nil {
		return nil, err
	}
	healthPath, err := stringValue(spec["healthPath"], 1, 2048, "healthPath")
	if err != nil || !validContainerHealthPath(healthPath) {
		return nil, errors.New("healthPath must be a valid absolute probe path")
	}
	revision, err := stringValue(spec["workloadRevision"], 1, 128, "workloadRevision")
	if err != nil || !containerRevision.MatchString(revision) {
		return nil, errors.New("workloadRevision must be a valid revision identifier")
	}

	environment := map[string]any{}
	if raw, present := spec["environment"]; present {
		parsed := objectValue(raw)
		if parsed == nil || len(parsed) > 64 {
			return nil, errors.New("environment must be an object of at most 64 strings")
		}
		for key, value := range parsed {
			environment[key] = value
		}
	}
	for name, raw := range environment {
		value, err := stringValue(raw, 0, 4096, "environment."+name)
		if err != nil || !containerEnvName.MatchString(name) || reservedContainerName(name) || strings.ContainsRune(value, 0) {
			return nil, errors.New("invalid Container environment entry")
		}
	}

	names, err := sensitiveNames(spec)
	if err != nil {
		return nil, err
	}
	for _, rawName := range names {
		name := rawName.(string)
		if reservedContainerName(name) {
			return nil, errors.New("invalid Container private-input name")
		}
		if _, public := environment[name]; public {
			return nil, errors.New("public environment and private input names must be distinct")
		}
	}

	outbound := false
	if raw, present := spec["outboundInternet"]; present {
		var ok bool
		if outbound, ok = raw.(bool); !ok {
			return nil, errors.New("outboundInternet must be a boolean")
		}
	}
	return map[string]any{
		"image": image, "httpPort": port, "healthPath": healthPath,
		"workloadRevision": revision, "environment": environment,
		"requiredSensitiveVars": names, "outboundInternet": outbound,
	}, nil
}

func reservedContainerName(name string) bool {
	return strings.HasPrefix(name, "CLOUDFLARE_") || strings.HasPrefix(name, "TAKOFORM_")
}

func validContainerImage(image string) bool {
	if len(image) == 0 || len(image) > 512 {
		return false
	}
	match := containerImagePattern.FindStringSubmatch(image)
	if match == nil {
		return false
	}
	registry, port, repository := match[1], match[2], match[3]
	if strings.HasSuffix(registry, ".") {
		return false
	}
	if registry != "localhost" && !validFetchHost(registry) {
		return false
	}
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	for _, part := range strings.Split(repository, "/") {
		if !containerRepositoryPart.MatchString(part) {
			return false
		}
	}
	return true
}

func validContainerHealthPath(path string) bool {
	if path == "/" {
		return true
	}
	if len(path) < 2 || len(path) > 2048 || !strings.HasPrefix(path, "/") {
		return false
	}
	for _, part := range strings.Split(path[1:], "/") {
		if !containerHealthPart.MatchString(part) {
			return false
		}
		decoded, err := url.PathUnescape(part)
		if err != nil || !utf8.ValidString(decoded) || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\") || containsControl(decoded) {
			return false
		}
	}
	return true
}

func containsControl(value string) bool {
	for _, r := range value {
		if r < 32 || r == 127 {
			return true
		}
	}
	return false
}
