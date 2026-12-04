package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

func TestV1PlanReplacesKnownImmutableFieldsWithUnknownSiblings(t *testing.T) {
	ref := func(uid string) map[string]any { return map[string]any{"resourceUid": uid} }
	for _, tc := range []struct {
		form, unknown, changed string
		before, after          map[string]any
		wantReplace            bool
	}{
		{edgev1.WorkerCustomDomainURL, "worker", "hostname",
			map[string]any{"worker": ref("worker-1"), "hostname": "api.example.com"},
			map[string]any{"worker": ref("worker-1"), "hostname": "new.example.com"}, true},
		{edgev1.WorkerCustomDomainURL, "worker", "hostname",
			map[string]any{"worker": ref("worker-1"), "hostname": "api.example.com"},
			map[string]any{"worker": ref("worker-1"), "hostname": "API.EXAMPLE.COM."}, false},
		{edgev1.SQLiteMigrationApplicationURL, "database", "migration_set",
			map[string]any{"database": ref("db-1"), "migrationSet": ref("migration-1")},
			map[string]any{"database": ref("db-1"), "migrationSet": ref("migration-2")}, true},
	} {
		t.Run(fmt.Sprintf("%s%s/%t", tc.form, tc.changed, tc.wantReplace), func(t *testing.T) {
			ctx := t.Context()
			r := &v1Resource{def: v1FormByURLForTest(t, tc.form)}
			schema := v1SchemaForTest(t, r)
			before := v1PlanForTest(t, schema, "example")
			after := before
			for _, pair := range []struct {
				plan *tfsdk.Plan
				spec map[string]any
			}{{&before, tc.before}, {&after, tc.after}} {
				value, err := v1StateSpec(ctx, r.def, pair.spec)
				if err != nil {
					t.Fatal(err)
				}
				if d := pair.plan.SetAttribute(ctx, path.Root("spec"), value); d.HasError() {
					t.Fatal(d)
				}
			}
			if tc.form == edgev1.WorkerCustomDomainURL && !tc.wantReplace {
				if d := after.SetAttribute(ctx, path.Root("spec").AtName("hostname"), types.StringValue("API.EXAMPLE.COM.")); d.HasError() {
					t.Fatal(d)
				}
			}
			if d := after.SetAttribute(ctx, path.Root("spec").AtName(tc.unknown).AtName("resource_uid"), types.StringUnknown()); d.HasError() {
				t.Fatal(d)
			}
			req := resource.ModifyPlanRequest{Plan: after, State: tfsdk.State{Schema: before.Schema, Raw: before.Raw}}
			resp := resource.ModifyPlanResponse{Plan: after}
			r.ModifyPlan(ctx, req, &resp)
			want := path.Root("spec").AtName(tc.changed)
			if resp.Diagnostics.HasError() || tc.wantReplace && (len(resp.RequiresReplace) != 1 || !resp.RequiresReplace[0].Equal(want)) || !tc.wantReplace && len(resp.RequiresReplace) != 0 {
				t.Fatalf("replacement paths = %v, diagnostics = %v", resp.RequiresReplace, resp.Diagnostics)
			}
		})
	}
}

func TestV1PlanHandlesPrivateInputRotationByForm(t *testing.T) {
	for _, form := range []string{edgev1.WorkerVersionURL, edgev1.ContainerURL} {
		t.Run(form, func(t *testing.T) {
			ctx := t.Context()
			r := &v1Resource{def: v1FormByURLForTest(t, form)}
			schema := v1SchemaForTest(t, r)
			r.data = &v1ProviderData{runtimeInputNonce: "rotate"}
			spec := map[string]any{"requiredSensitiveVars": []any{"API_KEY"}}
			if form == edgev1.WorkerVersionURL {
				spec["worker"] = map[string]any{"resourceUid": "worker-1"}
				spec["bundle"] = map[string]any{"resourceUid": "bundle-1"}
				spec["handlers"] = []any{"fetch"}
			} else {
				spec["image"] = "ghcr.io/example/container@sha256:" + strings.Repeat("a", 64)
				spec["httpPort"], spec["healthPath"], spec["workloadRevision"] = 8080, "/health", "r1"
			}
			state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
			record := hostv1.Resource{UID: "uid-1", Name: "example", Form: form, Generation: 1, Phase: "idle",
				Spec: spec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec}, LastOperation: "op-1"}
			var diags resource.ReadResponse
			v1WriteResource(ctx, &state, r.def, record, &diags.Diagnostics)
			if diags.Diagnostics.HasError() {
				t.Fatal(diags.Diagnostics)
			}
			if d := state.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringValue("previous")); d.HasError() {
				t.Fatal(d)
			}
			plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
			resp := resource.ModifyPlanResponse{Plan: plan}
			r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			var fields map[string]tftypes.Value
			if err := resp.Plan.Raw.As(&fields); err != nil {
				t.Fatal(err)
			}
			var nonce string
			if err := fields["private_input_nonce"].As(&nonce); nonce != "rotate" || err != nil {
				t.Fatalf("nonce = %q (%v)", nonce, err)
			}
			if form == edgev1.WorkerVersionURL {
				if len(resp.RequiresReplace) != 1 || !resp.RequiresReplace[0].Equal(path.Root("private_input_nonce")) {
					t.Fatalf("replacement paths = %v", resp.RequiresReplace)
				}
				return
			}
			if len(resp.RequiresReplace) != 0 {
				t.Fatalf("Container rotation requires replacement: %v", resp.RequiresReplace)
			}
			for _, field := range []string{"generation", "confirmed_generation", "phase", "observed_json", "output_json", "last_operation"} {
				if fields[field].IsKnown() {
					t.Errorf("computed %s remained known", field)
				}
			}
		})
	}
}

func TestV1ContainerNoOpOmitsRetainedPrivateInputs(t *testing.T) {
	const form = edgev1.ContainerURL
	spec := map[string]any{"image": "ghcr.io/example/container@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
		"healthPath": "/health", "workloadRevision": "r1", "requiredSensitiveVars": []any{"API_KEY"}}
	record := hostv1.Resource{UID: "uid-1", Form: form, Name: "example", Generation: 1, Phase: "idle", Spec: spec,
		Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec}, LastOperation: "op-1", CreatedAt: "2026-12-04T10:00:00Z",
		Observed: map[string]any{}, Output: map[string]any{}}
	var calls []string
	data := v1ConfiguredDataForTest(t, &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		const resourcePath = "/api/resources/uid-1"
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "PUT " + resourcePath:
			calls = append(calls, req.Method)
			var payload map[string]json.RawMessage
			if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if _, present := payload["privateInputs"]; present {
				t.Error("no-op update sent privateInputs")
			}
			return v1HTTPResponse(http.StatusNoContent, ""), nil
		case "GET " + resourcePath:
			calls = append(calls, req.Method)
			body, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			return v1HTTPResponse(http.StatusOK, string(body)), nil
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
			return nil, nil
		}
	})})
	data.runtimeInputNonce = "stable"
	data.runtimeInputs = map[string]string{"API_KEY": "private-value"}
	r, schema := v1ResourceForTest(t, data, form)
	state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
	ctx := t.Context()
	var resp resource.UpdateResponse
	v1WriteResource(ctx, &state, r.def, record, &resp.Diagnostics)
	resp.Diagnostics.Append(state.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringValue("stable"))...)
	if resp.Diagnostics.HasError() {
		t.Fatal(resp.Diagnostics)
	}
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}}, &resp)
	if resp.Diagnostics.HasError() || !resp.State.Raw.Equal(state.Raw) || !slices.Equal(calls, []string{"PUT", "GET"}) {
		t.Fatalf("no-op update calls=%v, state equal=%t, diagnostics=%v", calls, resp.State.Raw.Equal(state.Raw), resp.Diagnostics)
	}
}
