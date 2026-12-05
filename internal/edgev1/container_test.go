package edgev1

import (
	"reflect"
	"strings"
	"testing"
)

func TestContainerSpecNormalization(t *testing.T) {
	image := "registry.example:443/ns/my_app:RC.1@sha256:" + strings.Repeat("d", 64)
	got, err := NormalizeSpec(ContainerURL, map[string]any{
		"image":                 image,
		"httpPort":              8080,
		"healthPath":            "/health/%E6%AD%A3",
		"workloadRevision":      "1-RC",
		"requiredSensitiveVars": []string{"Z_TOKEN", "API_TOKEN"},
	})
	if err != nil {
		t.Fatalf("normalize valid Container: %v", err)
	}
	want := map[string]any{
		"image":                 image,
		"httpPort":              8080,
		"healthPath":            "/health/%E6%AD%A3",
		"workloadRevision":      "1-RC",
		"environment":           map[string]any{},
		"requiredSensitiveVars": []any{"API_TOKEN", "Z_TOKEN"},
		"outboundInternet":      false,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized Container = %#v, want %#v", got, want)
	}
	for _, validImage := range []string{
		"localhost/app@sha256:" + strings.Repeat("b", 64),
		"localhost:5000/ns/app:v1@sha256:" + strings.Repeat("c", 64),
		"registry.local/app@sha256:" + strings.Repeat("a", 64),
	} {
		if _, err := NormalizeSpec(ContainerURL, map[string]any{
			"image": validImage, "httpPort": 8080, "healthPath": "/health", "workloadRevision": "rev-1",
		}); err != nil {
			t.Fatalf("rejected valid Container image %q: %v", validImage, err)
		}
	}
}

func TestContainerSpecRejectsInvalidInputs(t *testing.T) {
	base := map[string]any{
		"image":    "registry.example/app@sha256:" + strings.Repeat("a", 64),
		"httpPort": 8080, "healthPath": "/health", "workloadRevision": "rev-1",
	}
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{"unpinned image", "image", "registry.example/app:latest"},
		{"implicit registry", "image", "app@sha256:" + strings.Repeat("a", 64)},
		{"ipv4 registry", "image", "127.0.0.1/app@sha256:" + strings.Repeat("a", 64)},
		{"localhost zero port", "image", "localhost:0/app@sha256:" + strings.Repeat("a", 64)},
		{"trailing dot registry", "image", "registry.example./app@sha256:" + strings.Repeat("a", 64)},
		{"legacy numeric registry", "image", "127.1/app@sha256:" + strings.Repeat("a", 64)},
		{"invalid port", "image", "registry.example:65536/app@sha256:" + strings.Repeat("a", 64)},
		{"health query", "healthPath", "/health?ready=1"},
		{"health traversal", "healthPath", "/%2e%2e"},
		{"health decoded slash", "healthPath", "/%2f"},
		{"health decoded backslash", "healthPath", "/%5c"},
		{"health invalid UTF-8", "healthPath", "/%FF"},
		{"health decoded control", "healthPath", "/%00"},
		{"health empty segment", "healthPath", "/probe//ready"},
		{"reserved environment", "environment", map[string]any{"TAKOFORM_TOKEN": "x"}},
		{"reserved sensitive name", "requiredSensitiveVars", []string{"CLOUDFLARE_TOKEN"}},
		{"oversized environment value", "environment", map[string]any{"PUBLIC": strings.Repeat("界", 4097)}},
		{"null egress flag", "outboundInternet", nil},
		{"invalid revision", "workloadRevision", "_revision"},
		{"unknown field", "privateInputs", map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := make(map[string]any, len(base)+1)
			for key, value := range base {
				spec[key] = value
			}
			spec[tc.field] = tc.value
			if _, err := NormalizeSpec(ContainerURL, spec); err == nil {
				t.Fatalf("accepted invalid %s", tc.field)
			}
		})
	}
	spec := make(map[string]any, len(base)+2)
	for key, value := range base {
		spec[key] = value
	}
	spec["environment"] = map[string]any{"TOKEN": "visible"}
	spec["requiredSensitiveVars"] = []string{"TOKEN"}
	if _, err := NormalizeSpec(ContainerURL, spec); err == nil {
		t.Fatal("accepted a name declared as both public and private")
	}
}

func TestCustomDomainUsesDNSNameRules(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  string
		ok    bool
	}{
		{"WWW.Example.COM.", "www.example.com", true},
		{"example.com", "example.com", true},
		{"xn--bcher-kva.example", "xn--bcher-kva.example", true},
		{"xn--a.example", "", false},
		{"localhost", "", false},
		{"service.localhost", "service.localhost", true},
		{"service.local", "service.local", true},
		{"service.internal", "service.internal", true},
		{"service.home.arpa", "service.home.arpa", true},
		{"127.example", "127.example", true},
		{"127.0.0.1", "", false},
		{"127.1", "", false},
		{"0177.0.0.1", "", false},
		{"0x7f.0.0.1", "", false},
		{"example.0x" + strings.Repeat("a", 40), "", false},
		{"2130706433", "", false},
		{"0x7f000001", "", false},
		{"a..example", "", false},
	} {
		got, ok := CanonicalCustomDomainHostname(tc.input)
		if got != tc.want || ok != tc.ok {
			t.Errorf("CanonicalCustomDomainHostname(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestArtifactURLRequiresPublicHTTPSHost(t *testing.T) {
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"https://artifacts.example/build/manifest.json", true},
		{"HTTPS://artifacts.example:443/build", true},
		{"https://%61rtifacts.example/build", true},
		{"https://b%C3%BCcher.example/build", true},
		{"https://ab--%C3%A9.example/build", true},
		{"https://xn--bcher-kva.example/build", true},
		{"https://xn--a.example/build", false},
		{"https://%D9%AC.example/build", false},
		{"https://%FF.example/build", false},
		{"http://artifacts.example/build", false},
		{"https://user@artifacts.example/build", false},
		{"https://localhost/build", false},
		{"https://artifact.local/build", true},
		{"https://artifact.internal/build", true},
		{"https://127.0.0.1/build", false},
		{"https://[::1]/build", false},
		{"https://127.1/build", false},
		{"https://0x7f.1/build", false},
		{"https://2130706433/build", false},
		{"https://artifacts.example/build?token=x", false},
		{"https://artifacts.example/build#fragment", false},
		{"https://artifacts.example\\@evil.test/path", false},
		{"https://artifacts.example:0/build", false},
		{"https://artifacts.example:0443/build", false},
		{"https://artifacts.example:/build", false},
		{"https://artifacts.example:65536/build", false},
	} {
		if got := validArtifactURL(tc.url); got != tc.ok {
			t.Errorf("validArtifactURL(%q) = %v, want %v", tc.url, got, tc.ok)
		}
	}
}
