package edgev2

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestContainerSpecMatchesFrozenPublicFields(t *testing.T) {
	validImage := "registry.example:443/ns/my_app:RC.1@sha256:" + strings.Repeat("d", 64)
	valid := map[string]any{
		"image": validImage, "httpPort": 65535, "healthPath": "/probe/%E6%AD%A3/readiness.json", "workloadRevision": "revision_1",
	}
	body, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	resource, err := Decode(ContainerURL, body)
	if err != nil || resource.(*ContainerSpec).Image != validImage {
		t.Fatalf("valid exact Container spec was refused: %v", err)
	}
	if _, err := Decode(strings.Replace(ContainerURL, "0.2.0", "0.1.0", 1), body); err == nil {
		t.Fatal("legacy Container URL was selected")
	}
	for _, tc := range []struct {
		field string
		value any
	}{
		{"image", "https://" + validImage},
		{"image", "implicit/app@sha256:" + strings.Repeat("d", 64)},
		{"image", "registry.example:65536/app@sha256:" + strings.Repeat("d", 64)},
		{"image", "registry.example/app:latest"},
		{"image", "registry.example/app@sha256:" + strings.Repeat("D", 64)},
		{"image", "registry.example/app--bad@sha256:" + strings.Repeat("d", 64)},
		{"httpPort", 0}, {"httpPort", 65536}, {"httpPort", 1.5}, {"httpPort", "80"},
		{"healthPath", "relative"}, {"healthPath", "/health?x"}, {"healthPath", "/health#x"},
		{"healthPath", "/health//more"}, {"healthPath", "/health/"}, {"healthPath", "/%2E%2e"},
		{"healthPath", "/%2f"}, {"healthPath", "/%5c"}, {"healthPath", "/%FF"}, {"healthPath", "/%"},
		{"healthPath", "/%00"}, {"healthPath", "/健康"}, {"healthPath", "/" + strings.Repeat("a", 2048)},
		{"workloadRevision", ""}, {"workloadRevision", strings.Repeat("a", 129)},
		{"environment", nil}, {"environment", map[string]string{"CLOUDFLARE_TOKEN": "unsafe"}},
		{"environment", map[string]string{strings.Repeat("a", 65): ""}},
		{"environment", map[string]string{"VALUE": "\x00"}},
		{"environment", map[string]string{"VALUE": strings.Repeat("正", 4097)}},
		{"requiredSensitiveVars", nil}, {"requiredSensitiveVars", []string{"API_TOKEN", "API_TOKEN"}},
		{"requiredSensitiveVars", []string{"TAKOFORM_TOKEN"}}, {"requiredSensitiveVars", []string{"api"}},
		{"outboundInternet", "true"}, {"outboundInternet", nil}, {"privateInputs", map[string]string{}},
	} {
		fields := make(map[string]any, len(valid)+1)
		for name, value := range valid {
			fields[name] = value
		}
		fields[tc.field] = tc.value
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Decode(ContainerURL, raw); err == nil {
			t.Errorf("accepted invalid field %s with fixture value %T", tc.field, tc.value)
		}
	}
	valid["environment"] = map[string]string{"ACCEPTED": "public"}
	valid["requiredSensitiveVars"] = []string{"ACCEPTED"}
	raw, _ := json.Marshal(valid)
	if _, err := Decode(ContainerURL, raw); err == nil {
		t.Fatal("public environment and private declaration collision accepted")
	}
}
