package edgev2

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

type ContainerSpec struct {
	Image                 string            `json:"image"`
	HTTPPort              int               `json:"httpPort"`
	HealthPath            string            `json:"healthPath"`
	WorkloadRevision      string            `json:"workloadRevision"`
	Environment           map[string]string `json:"environment,omitempty"`
	RequiredSensitiveVars []string          `json:"requiredSensitiveVars,omitempty"`
	OutboundInternet      *bool             `json:"outboundInternet,omitempty"`
}

var (
	containerImageRE   = regexp.MustCompile(`^([a-z0-9.-]+)(?::([0-9]{1,5}))?/([^@]+)@sha256:[a-f0-9]{64}$`)
	containerRepoRE    = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*$`)
	containerTagRE     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	containerPathRE    = regexp.MustCompile(`^(?:[A-Za-z0-9._~!$&'()*+,;=:@-]|%[a-fA-F0-9]{2})+$`)
	containerEnvNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
	containerSecretRE  = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
)

func validateContainerSpec(spec map[string]any) error {
	if err := only(spec, "image", "httpPort", "healthPath", "workloadRevision", "environment", "requiredSensitiveVars", "outboundInternet"); err != nil {
		return err
	}
	image, _ := spec["image"].(string)
	if !validContainerImage(image) {
		return errors.New("image must be a digest-pinned OCI reference with an explicit registry")
	}
	if err := integer(spec["httpPort"], 1, 65535, "httpPort"); err != nil {
		return err
	}
	healthPath, _ := spec["healthPath"].(string)
	if !validContainerHealthPath(healthPath) {
		return errors.New("healthPath must be a valid absolute probe path")
	}
	revision, _ := spec["workloadRevision"].(string)
	if !uidRE.MatchString(revision) {
		return errors.New("workloadRevision must be a valid revision identifier")
	}
	environment := map[string]any{}
	if raw, present := spec["environment"]; present {
		var ok bool
		if environment, ok = raw.(map[string]any); !ok || len(environment) > 64 {
			return errors.New("environment must be an object of at most 64 strings")
		}
	}
	for name, raw := range environment {
		value, ok := raw.(string)
		if !ok || !containerEnvNameRE.MatchString(name) || containerReservedName(name) ||
			utf8.RuneCountInString(value) > 4096 || strings.ContainsRune(value, 0) {
			return errors.New("invalid Container environment entry")
		}
	}
	if raw, present := spec["requiredSensitiveVars"]; present {
		names, ok := raw.([]any)
		if !ok || len(names) > 64 {
			return errors.New("requiredSensitiveVars must be an array of at most 64 names")
		}
		seen := make(map[string]bool, len(names))
		for _, rawName := range names {
			name, ok := rawName.(string)
			_, public := environment[name]
			if !ok || !containerSecretRE.MatchString(name) || containerReservedName(name) || public || seen[name] {
				return errors.New("invalid Container private-input name")
			}
			seen[name] = true
		}
	}
	if raw, present := spec["outboundInternet"]; present {
		if _, ok := raw.(bool); !ok {
			return errors.New("outboundInternet must be a boolean")
		}
	}
	return nil
}

func containerReservedName(name string) bool {
	return strings.HasPrefix(name, "CLOUDFLARE_") || strings.HasPrefix(name, "TAKOFORM_")
}

func validContainerImage(image string) bool {
	if len(image) > 512 {
		return false
	}
	ref := containerImageRE.FindStringSubmatch(image)
	if ref == nil {
		return false
	}
	registry, port, path := ref[1], ref[2], ref[3]
	if !IsCanonicalDNSHostname(registry) || port == "" && registry != "localhost" && !strings.Contains(registry, ".") {
		return false
	}
	if port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return false
		}
	}
	repository, tag, hasTag := strings.Cut(path, ":")
	if hasTag && !containerTagRE.MatchString(tag) {
		return false
	}
	for _, segment := range strings.Split(repository, "/") {
		if !containerRepoRE.MatchString(segment) {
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
	for _, segment := range strings.Split(path[1:], "/") {
		if !containerPathRE.MatchString(segment) {
			return false
		}
		decoded, err := url.PathUnescape(segment)
		if err != nil || !utf8.ValidString(decoded) || decoded == "." || decoded == ".." ||
			strings.ContainsAny(decoded, "/\\") || strings.ContainsFunc(decoded, func(r rune) bool { return r < 32 || r == 127 }) {
			return false
		}
	}
	return true
}
