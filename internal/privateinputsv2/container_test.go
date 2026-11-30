package privateinputsv2

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestContainerPrivateInputScalarAndAggregateLimits(t *testing.T) {
	const hostRoot = "https://api.example/v2"
	maximum := strings.Repeat("𐐷", 16384)
	document, err := json.Marshal(map[string]any{hostRoot: map[string]any{
		"scope": map[string]any{"prod": map[string]any{"app": map[string]string{"A": maximum}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(ContainerEnvironmentVariable, string(document))
	if values, present, err := LoadContainerOptional(hostRoot, "scope", "prod", "app", []string{"A"}); err != nil || !present || values["A"] != maximum {
		t.Fatal("process-local source refused the exact Form boundary")
	}
	for _, pair := range [][2]string{{"https://foreign.example/v2", "scope"}, {hostRoot + "/other", "scope"}, {hostRoot, "other-scope"}} {
		if values, present, err := LoadContainerOptional(pair[0], pair[1], "prod", "app", []string{"A"}); err != nil || present || values != nil {
			t.Fatal("a different Host root or scope selected private values")
		}
	}
	for _, values := range []map[string]string{
		{"A": strings.Repeat("a", 16385)},
		{"A": maximum, "B": "one extra byte"},
		{"A": ""}, {"A": "a\x00b"}, {"A": string([]byte{0xff})},
	} {
		if ValidContainerValues(values) {
			t.Fatal("accepted Container private values outside frozen Form bounds")
		}
	}
}
