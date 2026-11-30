package provider

import (
	"context"
	"maps"
	"os"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
	"github.com/tako0614/terraform-provider-takoform/internal/privateinputsv2"
)

func TestV2RunnerPrivateInputConfiguration(t *testing.T) {
	t.Setenv(privateinputsv2.EnvironmentVariable, "unused")
	if err := os.Unsetenv(privateinputsv2.EnvironmentVariable); err != nil {
		t.Fatal(err)
	}
	inputs := map[string]string{"APP_SESSION_SECRET": "test-value-not-for-diagnostics"}
	value, diags := types.MapValueFrom(context.Background(), types.StringType, inputs)
	if diags.HasError() {
		t.Fatal(diags)
	}
	cfg := v2ProviderConfig{
		Space:                types.StringValue("app-space"),
		RuntimeInputResource: types.StringValue("app-version"),
		RuntimeInputNonce:    types.StringValue("AAAAAAAAAAAAAAAAAAAAAA"),
		RuntimeInputs:        value,
	}
	name, got, err := v2RuntimeInputConfiguration(cfg)
	if err != nil || name != "app-version" || !maps.Equal(got, inputs) {
		t.Fatal("valid exact Runner input configuration was refused")
	}
	noValues := cfg
	noValues.RuntimeInputs = types.MapNull(types.StringType)
	if name, got, err := v2RuntimeInputConfiguration(noValues); err != nil || name == "" || len(got) != 0 {
		t.Fatal("nonce-only, value-free configuration was refused")
	}
	for _, tt := range []struct {
		name string
		edit func(*v2ProviderConfig)
	}{
		{"no resource", func(c *v2ProviderConfig) { c.RuntimeInputResource = types.StringNull() }},
		{"no default space", func(c *v2ProviderConfig) { c.Space = types.StringNull() }},
		{"missing nonce", func(c *v2ProviderConfig) { c.RuntimeInputNonce = types.StringNull() }},
		{"unknown value", func(c *v2ProviderConfig) {
			c.RuntimeInputs = types.MapValueMust(types.StringType, map[string]attr.Value{"APP_SESSION_SECRET": types.StringUnknown()})
		}},
		{"invalid name", func(c *v2ProviderConfig) {
			c.RuntimeInputs = types.MapValueMust(types.StringType, map[string]attr.Value{"invalid-secret-label": types.StringValue("secret-looking-value")})
		}},
		{"total too large", func(c *v2ProviderConfig) {
			elements := make(map[string]attr.Value)
			for i := 'A'; i <= 'Z'; i++ {
				elements["ONE_"+string(i)] = types.StringValue(strings.Repeat("A", 32768))
				elements["TWO_"+string(i)] = types.StringValue(strings.Repeat("A", 32768))
			}
			c.RuntimeInputs = types.MapValueMust(types.StringType, elements)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bad := cfg
			tt.edit(&bad)
			if _, _, err := v2RuntimeInputConfiguration(bad); err == nil ||
				strings.Contains(err.Error(), "test-value-not-for-diagnostics") ||
				strings.Contains(err.Error(), "invalid-secret-label") {
				t.Fatal("invalid Runner input accepted or diagnostic contains supplied private data")
			}
		})
	}
	t.Setenv(privateinputsv2.EnvironmentVariable, "{}")
	if _, _, err := v2RuntimeInputConfiguration(cfg); err == nil {
		t.Fatal("mixed process and ephemeral inputs accepted")
	}
}

func TestV2RunnerPrivateInputsStayBoundAcrossCreateUpdateAndContinuationSelection(t *testing.T) {
	t.Setenv(privateinputsv2.EnvironmentVariable, `{"foreign":{"foreign-version":{"APP_SESSION_SECRET":"foreign-source"}}}`)
	resource := &v2Resource{
		def: v2FormDef{form: edgev2.WorkerVersionURL},
		data: &v2ProviderData{
			space: "app-space", runtimeInputResource: "app-version",
			runtimeInputs: map[string]string{"APP_SESSION_SECRET": "local-test-value"},
		},
	}
	spec := map[string]any{"requiredSensitiveVars": []any{"APP_SESSION_SECRET"}}
	discovery := hostv2.Discovery{}
	discovery.Capabilities.PrivateInputs = true
	support := hostv2.Support{PrivateInputs: true}
	created, names, err := resource.privateInputs("app-space", "app-version", spec, discovery, support)
	if err != nil || created == nil || (*created)["APP_SESSION_SECRET"] != "local-test-value" || len(names) != 1 {
		t.Fatal("Create could not select the exact declared source")
	}
	(*created)["APP_SESSION_SECRET"] = "caller-local-change"
	continued, present, err := resource.selectedPrivateInputs("app-space", "app-version", names)
	if err != nil || !present || continued["APP_SESSION_SECRET"] != "local-test-value" {
		t.Fatal("same-Operation continuation could not reselect the original map")
	}
	for _, target := range [][2]string{{"foreign", "foreign-version"}, {"app-space", "other-version"}} {
		if _, _, err := resource.privateInputs(target[0], target[1], spec, discovery, support); err == nil {
			t.Fatal("Create accepted private inputs for a different Space or resource")
		}
	}
	if _, _, err := resource.privateInputs("app-space", "app-version", map[string]any{}, discovery, support); err == nil {
		t.Fatal("bound inputs were accepted with no declared names")
	}
	mismatch := map[string]any{"requiredSensitiveVars": []any{"OIDC_CLIENT_ID"}}
	if _, _, err := resource.privateInputsForUpdate("app-space", "app-version", mismatch); err == nil {
		t.Fatal("Update treated a mismatched supplied map as omission")
	}
	otherForm := &v2Resource{def: v2FormDef{form: edgev2.ModuleWorkerURL}, data: resource.data}
	if values, present, err := otherForm.selectedPrivateInputs("app-space", "app-version", names); err != nil || present || len(values) != 0 {
		t.Fatal("non-WorkerVersion continuation selected the Runner's private map")
	}
	resource.data.runtimeInputs = nil
	if values, names, err := resource.privateInputsForUpdate("app-space", "app-version", spec); err != nil || values != nil || names != nil {
		t.Fatal("Update without a supplied map should retain Host values")
	}
}
