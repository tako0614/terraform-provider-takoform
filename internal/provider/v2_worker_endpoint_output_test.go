package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
)

func TestV2WorkerEndpointPublishesCanonicalHostURL(t *testing.T) {
	ctx := context.Background()
	data := &v2ProviderData{hostAPIRoot: "https://host.example/v2", storeID: "scope"}
	endpoint, endpointSchema := v2TestResource(t, data, edgev2.WorkerEndpointURL)
	urlAttribute, ok := endpointSchema.Schema.Attributes["url"].(schema.StringAttribute)
	if !ok || !urlAttribute.Computed || urlAttribute.Optional || urlAttribute.Required {
		t.Fatal("WorkerEndpoint must expose a computed-only URL")
	}
	_, workerSchema := v2TestResource(t, data, edgev2.ModuleWorkerURL)
	if _, ok := workerSchema.Schema.Attributes["url"]; ok {
		t.Fatal("ModuleWorker must not expose the WorkerEndpoint URL")
	}

	state := tfsdk.State{Schema: endpointSchema.Schema, Raw: v2RawState(t, endpointSchema)}
	op := hostv2.Operation{ID: "endpoint-create", ResourceUID: "endpoint-uid", Generation: 1}
	var diags diag.Diagnostics
	endpoint.writePending(ctx, &state, "space", "app", op, "first-intent", v2WorkerAddress{}, &diags)
	pendingURL, pendingDiags := v2GetString(ctx, state, "url")
	if diags.HasError() || pendingDiags.HasError() || !pendingURL.IsNull() {
		t.Fatalf("pending create should not infer a URL: %v %v", diags, pendingDiags)
	}

	record := v2EndpointOutputResource()
	endpoint.writeResource(ctx, &state, record, "", "", &diags)
	currentURL, urlDiags := v2GetString(ctx, state, "url")
	if diags.HasError() || urlDiags.HasError() || currentURL.ValueString() != "https://app.example.net/" {
		t.Fatalf("valid exact output was not projected: %v %v", diags, urlDiags)
	}
	op.ID, op.Generation = "endpoint-update", 2
	endpoint.writePending(ctx, &state, "space", "app", op, "second-intent", v2WorkerAddress{url: currentURL}, &diags)
	record.Generation = 2
	endpoint.writeResource(ctx, &state, record, "", "", &diags)
	afterUpdate, afterDiags := v2GetString(ctx, state, "url")
	if diags.HasError() || afterDiags.HasError() || afterUpdate != currentURL {
		t.Fatalf("unchanged URL did not survive an accepted update: %v %v", diags, afterDiags)
	}
}

func TestV2WorkerEndpointRefusesUnusableOrChangedOutputWithoutWritingState(t *testing.T) {
	ctx := context.Background()
	data := &v2ProviderData{hostAPIRoot: "https://host.example/v2", storeID: "scope"}
	endpoint, endpointSchema := v2TestResource(t, data, edgev2.WorkerEndpointURL)
	state := tfsdk.State{Schema: endpointSchema.Schema, Raw: v2RawState(t, endpointSchema)}
	var diags diag.Diagnostics
	endpoint.writeResource(ctx, &state, v2EndpointOutputResource(), "", "", &diags)
	if diags.HasError() {
		t.Fatalf("seed exact read: %v", diags)
	}
	for _, tc := range []struct {
		name   string
		output map[string]any
		want   string
	}{
		{"missing", nil, "Invalid Host WorkerEndpoint output"},
		{"hostname mismatch", map[string]any{"hostname": "app.example.net", "url": "https://wrong.example/"}, "Invalid Host WorkerEndpoint output"},
		{"noncanonical hostname", map[string]any{"hostname": "APP.example.net", "url": "https://APP.example.net/"}, "Invalid Host WorkerEndpoint output"},
		{"overlong hostname", map[string]any{"hostname": strings.Repeat("a", 64) + ".example.net"}, "Invalid Host WorkerEndpoint output"},
		{"credential-bearing URL", map[string]any{"hostname": "app.example.net", "url": "https://DO_NOT_PRINT@app.example.net/"}, "Invalid Host WorkerEndpoint output"},
		{"changed same-UID address", map[string]any{"hostname": "other.example.net", "url": "https://other.example.net/"}, "Host WorkerEndpoint address changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := v2EndpointOutputResource()
			record.Output = tc.output
			record.Generation = 2
			copy := state
			var refused diag.Diagnostics
			endpoint.writeResource(ctx, &copy, record, "", "", &refused)
			if !refused.HasError() || len(refused) != 1 || refused[0].Summary() != tc.want {
				t.Fatalf("unexpected diagnostics: %v", refused)
			}
			if strings.Contains(refused[0].Detail(), "DO_NOT_PRINT") || !copy.Raw.Equal(state.Raw) {
				t.Fatal("invalid output escaped diagnostics or changed the prior state")
			}
		})
	}
}

func v2EndpointOutputResource() hostv2.Resource {
	return hostv2.Resource{
		Form: edgev2.WorkerEndpointURL, Name: "app", Space: "space", UID: "endpoint-uid",
		Generation: 1, Phase: "idle",
		Spec: map[string]any{"worker": map[string]any{"resourceUid": "worker-uid"}},
		Output: map[string]any{
			"hostname": "app.example.net",
			"url":      "https://app.example.net/",
		},
	}
}
