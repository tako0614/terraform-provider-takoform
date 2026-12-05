package provider

import (
	"encoding/json"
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
		name          string
		form          string
		unknownPath   path.Path
		before, after map[string]any
		overrideHost  string
		wantPaths     []path.Path
	}{
		{
			name:        "WorkerCustomDomain unknown worker and changed hostname replaces both",
			form:        edgev1.WorkerCustomDomainURL,
			unknownPath: path.Root("spec").AtName("worker").AtName("resource_uid"),
			before:      map[string]any{"worker": ref("worker-1"), "hostname": "api.example.com"},
			after:       map[string]any{"worker": ref("worker-1"), "hostname": "new.example.com"},
			wantPaths:   []path.Path{path.Root("spec").AtName("hostname"), path.Root("spec").AtName("worker")},
		},
		{
			name:         "WorkerCustomDomain unknown worker and equivalent hostname replaces only worker",
			form:         edgev1.WorkerCustomDomainURL,
			unknownPath:  path.Root("spec").AtName("worker").AtName("resource_uid"),
			before:       map[string]any{"worker": ref("worker-1"), "hostname": "api.example.com"},
			after:        map[string]any{"worker": ref("worker-1"), "hostname": "API.EXAMPLE.COM."},
			overrideHost: "API.EXAMPLE.COM.",
			wantPaths:    []path.Path{path.Root("spec").AtName("worker")},
		},
		{
			name:        "SQLiteMigrationApplication unknown database and changed migration_set replaces both",
			form:        edgev1.SQLiteMigrationApplicationURL,
			unknownPath: path.Root("spec").AtName("database").AtName("resource_uid"),
			before:      map[string]any{"database": ref("db-1"), "migrationSet": ref("migration-1")},
			after:       map[string]any{"database": ref("db-1"), "migrationSet": ref("migration-2")},
			wantPaths:   []path.Path{path.Root("spec").AtName("database"), path.Root("spec").AtName("migration_set")},
		},
		{
			name:        "QueueConsumer unknown mutable dead_letter_queue keeps in-place update",
			form:        edgev1.QueueConsumerURL,
			unknownPath: path.Root("spec").AtName("dead_letter_queue").AtName("resource_uid"),
			before: map[string]any{
				"worker": ref("worker-1"), "queue": ref("q-1"), "deadLetterQueue": ref("dlq-1"),
				"maxBatchSize": 10, "maxBatchTimeoutSeconds": 5, "maxConcurrency": 1, "maxRetries": 3, "retryDelaySeconds": 0,
			},
			after: map[string]any{
				"worker": ref("worker-1"), "queue": ref("q-1"), "deadLetterQueue": ref("dlq-1"),
				"maxBatchSize": 20, "maxBatchTimeoutSeconds": 5, "maxConcurrency": 1, "maxRetries": 3, "retryDelaySeconds": 0,
			},
			wantPaths: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			r := &v1Resource{def: v1FormByURLForTest(t, tc.form)}
			schema := v1SchemaForTest(t, r)
			before := v1PlanForTest(t, schema, "example")
			if d := before.SetAttribute(ctx, path.Root("id"), types.StringValue("uid-1")); d.HasError() {
				t.Fatal(d)
			}
			if d := before.SetAttribute(ctx, path.Root("generation"), types.Int64Value(1)); d.HasError() {
				t.Fatal(d)
			}
			if d := before.SetAttribute(ctx, path.Root("confirmed_generation"), types.Int64Value(1)); d.HasError() {
				t.Fatal(d)
			}
			if d := before.SetAttribute(ctx, path.Root("phase"), types.StringValue("idle")); d.HasError() {
				t.Fatal(d)
			}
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
			if tc.overrideHost != "" {
				if d := after.SetAttribute(ctx, path.Root("spec").AtName("hostname"), v1HostnameSemanticStringValue{StringValue: types.StringValue(tc.overrideHost)}); d.HasError() {
					t.Fatal(d)
				}
			}
			if d := after.SetAttribute(ctx, tc.unknownPath, types.StringUnknown()); d.HasError() {
				t.Fatal(d)
			}
			req := resource.ModifyPlanRequest{Plan: after, State: tfsdk.State{Schema: before.Schema, Raw: before.Raw}}
			resp := resource.ModifyPlanResponse{Plan: after}
			r.ModifyPlan(ctx, req, &resp)
			if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != len(tc.wantPaths) {
				t.Fatalf("replacement paths = %v, want %v; diagnostics = %v", resp.RequiresReplace, tc.wantPaths, resp.Diagnostics)
			}
			for i, want := range tc.wantPaths {
				if !resp.RequiresReplace[i].Equal(want) {
					t.Fatalf("replacement[%d] = %v, want %v (all=%v)", i, resp.RequiresReplace[i], want, resp.RequiresReplace)
				}
			}
		})
	}
}

func TestV1PlanReplacesWorkerVersionWhenUpstreamBundleReplaced(t *testing.T) {
	ctx := t.Context()
	r := &v1Resource{def: v1FormByURLForTest(t, edgev1.WorkerVersionURL)}
	schema := v1SchemaForTest(t, r)
	specMap := map[string]any{
		"worker":   map[string]any{"resourceUid": "worker-1"},
		"bundle":   map[string]any{"resourceUid": "bundle-1"},
		"handlers": []any{"fetch"},
	}
	state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
	record := hostv1.Resource{
		UID: "version-1", Name: "v1", Form: edgev1.WorkerVersionURL, Generation: 1, Phase: "idle",
		Spec: specMap, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: specMap},
		Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: "2026-12-04T10:00:00Z",
	}
	var initResp resource.ReadResponse
	v1WriteResource(ctx, &state, r.def, record, &initResp.Diagnostics)
	if initResp.Diagnostics.HasError() {
		t.Fatal(initResp.Diagnostics)
	}
	// Upstream WorkerBundle is being replaced -> spec.bundle.resource_uid is Unknown!
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	if d := plan.SetAttribute(ctx, path.Root("spec").AtName("bundle").AtName("resource_uid"), types.StringUnknown()); d.HasError() {
		t.Fatal(d)
	}
	resp := resource.ModifyPlanResponse{Plan: plan}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
	want := path.Root("spec").AtName("bundle")
	if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != 1 || !resp.RequiresReplace[0].Equal(want) {
		t.Fatalf("WorkerBundle->WorkerVersion replacement paths = %v, want [%v]; diagnostics=%v", resp.RequiresReplace, want, resp.Diagnostics)
	}
}

func TestV1PlanUnconfirmedCreateRequiresReplaceAndErrorPhasePlansRepair(t *testing.T) {
	ctx := t.Context()

	t.Run("unconfirmed create on spec-less form plans RequiresReplace on id", func(t *testing.T) {
		r := &v1Resource{def: v1FormByURLForTest(t, edgev1.ModuleWorkerURL)}
		schema := v1SchemaForTest(t, r)
		state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
		record := hostv1.Resource{
			UID: "broken-worker", Name: "worker", Form: edgev1.ModuleWorkerURL, Generation: 1,
			Confirmed: nil, Phase: "error", Spec: map[string]any{}, Observed: map[string]any{}, Output: map[string]any{},
			LastOperation: "op-1", LastError: &hostv1.ResourceError{Code: "execution_failed", Message: "boom", Action: "create", Effect: "partial", At: "2026-12-04T10:00:00Z"},
			CreatedAt: "2026-12-04T10:00:00Z",
		}
		var initResp resource.ReadResponse
		v1WriteResource(ctx, &state, r.def, record, &initResp.Diagnostics)
		if initResp.Diagnostics.HasError() {
			t.Fatal(initResp.Diagnostics)
		}
		plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
		if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != 1 || !resp.RequiresReplace[0].Equal(path.Root("id")) {
			t.Fatalf("unconfirmed create RequiresReplace = %v, want [id]; diags=%v", resp.RequiresReplace, resp.Diagnostics)
		}
	})

	t.Run("confirmed resource in phase=error marks mutation outputs unknown to plan repair Update", func(t *testing.T) {
		r := &v1Resource{def: v1FormByURLForTest(t, edgev1.AtLeastOnceQueueURL)}
		schema := v1SchemaForTest(t, r)
		spec := map[string]any{"messageRetentionSeconds": 3600}
		state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
		record := hostv1.Resource{
			UID: "errored-queue", Name: "q1", Form: edgev1.AtLeastOnceQueueURL, Generation: 2,
			Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec}, Phase: "error",
			Spec: spec, Observed: map[string]any{}, Output: map[string]any{},
			LastOperation: "op-2", LastError: &hostv1.ResourceError{Code: "execution_failed", Message: "failed", Action: "update", Effect: "partial", At: "2026-12-04T10:00:00Z"},
			CreatedAt: "2026-12-04T10:00:00Z",
		}
		var initResp resource.ReadResponse
		v1WriteResource(ctx, &state, r.def, record, &initResp.Diagnostics)
		if initResp.Diagnostics.HasError() {
			t.Fatal(initResp.Diagnostics)
		}
		plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{State: state, Plan: plan}, &resp)
		if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != 0 {
			t.Fatalf("phase=error repair plan: replace=%v diags=%v", resp.RequiresReplace, resp.Diagnostics)
		}
		var fields map[string]tftypes.Value
		if err := resp.Plan.Raw.As(&fields); err != nil {
			t.Fatal(err)
		}
		for _, field := range []string{"generation", "confirmed_generation", "phase", "last_operation", "last_error_code", "last_error_message"} {
			if fields[field].IsKnown() {
				t.Errorf("phase=error repair plan kept %s known (%v)", field, fields[field])
			}
		}
	})
}

func TestV1PlanPrivateInputNonceValidationAndPreservation(t *testing.T) {
	ctx := t.Context()
	containerDef := v1FormByURLForTest(t, edgev1.ContainerURL)
	versionDef := v1FormByURLForTest(t, edgev1.WorkerVersionURL)

	baseContainerSpec := func(sensitive []any) map[string]any {
		return map[string]any{
			"image": "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
			"healthPath": "/health", "workloadRevision": "r1", "requiredSensitiveVars": sensitive,
		}
	}

	t.Run("non-null private_input_nonce with empty required_sensitive_vars errors on private_input_nonce", func(t *testing.T) {
		r := &v1Resource{def: containerDef, data: &v1ProviderData{runtimeInputNonce: "AAAAAAAAAAAAAAAAAAAAAA"}}
		schema := v1SchemaForTest(t, r)
		plan := v1PlanForTest(t, schema, "c1")
		specVal, err := v1StateSpec(ctx, r.def, baseContainerSpec([]any{}))
		if err != nil {
			t.Fatal(err)
		}
		if d := plan.SetAttribute(ctx, path.Root("spec"), specVal); d.HasError() {
			t.Fatal(d)
		}
		if d := plan.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringValue("AAAAAAAAAAAAAAAAAAAAAA")); d.HasError() {
			t.Fatal(d)
		}
		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{
			Config: tfsdk.Config{Schema: schema.Schema, Raw: plan.Raw},
			Plan:   plan,
		}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected error for private_input_nonce with empty required_sensitive_vars")
		}
	})

	t.Run("non-null private_input_nonce with missing provider runtime_input_nonce errors at plan time", func(t *testing.T) {
		r := &v1Resource{def: containerDef, data: &v1ProviderData{runtimeInputNonce: ""}}
		schema := v1SchemaForTest(t, r)
		plan := v1PlanForTest(t, schema, "c1")
		specVal, err := v1StateSpec(ctx, r.def, baseContainerSpec([]any{"API_KEY"}))
		if err != nil {
			t.Fatal(err)
		}
		if d := plan.SetAttribute(ctx, path.Root("spec"), specVal); d.HasError() {
			t.Fatal(d)
		}
		if d := plan.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringValue("AAAAAAAAAAAAAAAAAAAAAA")); d.HasError() {
			t.Fatal(d)
		}
		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{
			Config: tfsdk.Config{Schema: schema.Schema, Raw: plan.Raw},
			Plan:   plan,
		}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected plan-time error when provider runtime_input_nonce is missing")
		}
	})

	t.Run("preserves prior private_input_nonce when unconfigured and unknown with no provider nonce", func(t *testing.T) {
		r := &v1Resource{def: containerDef, data: &v1ProviderData{runtimeInputNonce: ""}}
		schema := v1SchemaForTest(t, r)
		spec := baseContainerSpec([]any{"API_KEY"})
		state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
		var initResp resource.ReadResponse
		v1WriteResource(ctx, &state, r.def, hostv1.Resource{
			UID: "c-uid", Name: "c1", Form: edgev1.ContainerURL, Generation: 1, Phase: "idle",
			Spec: spec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec},
			Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: "2026-12-04T10:00:00Z",
		}, &initResp.Diagnostics)
		if initResp.Diagnostics.HasError() {
			t.Fatal(initResp.Diagnostics)
		}
		if d := state.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringValue("prior-nonce")); d.HasError() {
			t.Fatal(d)
		}
		cfg := v1PlanForTest(t, schema, "c1")
		specVal, _ := v1StateSpec(ctx, r.def, spec)
		_ = cfg.SetAttribute(ctx, path.Root("spec"), specVal)
		plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
		_ = plan.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringUnknown())

		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{
			Config: tfsdk.Config{Schema: schema.Schema, Raw: cfg.Raw},
			State:  state,
			Plan:   plan,
		}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
		if got := v1StringValue(ctx, resp.Plan, "private_input_nonce", &resp.Diagnostics); !got.Equal(types.StringValue("prior-nonce")) {
			t.Fatalf("private_input_nonce = %v, want prior-nonce", got)
		}
	})

	t.Run("imported WorkerVersion with null prior nonce does not auto-populate provider nonce or force replacement", func(t *testing.T) {
		r := &v1Resource{def: versionDef, data: &v1ProviderData{runtimeInputNonce: "other-resource-nonce"}}
		schema := v1SchemaForTest(t, r)
		spec := map[string]any{
			"worker": map[string]any{"resourceUid": "w-1"}, "bundle": map[string]any{"resourceUid": "b-1"},
			"handlers": []any{"fetch"}, "requiredSensitiveVars": []any{"API_KEY"},
		}
		state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
		var initResp resource.ReadResponse
		v1WriteResource(ctx, &state, r.def, hostv1.Resource{
			UID: "wv-imported", Name: "v1", Form: edgev1.WorkerVersionURL, Generation: 1, Phase: "idle",
			Spec: spec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec},
			Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: "2026-12-04T10:00:00Z",
		}, &initResp.Diagnostics)
		if initResp.Diagnostics.HasError() {
			t.Fatal(initResp.Diagnostics)
		}
		cfg := v1PlanForTest(t, schema, "v1")
		specVal, _ := v1StateSpec(ctx, r.def, spec)
		_ = cfg.SetAttribute(ctx, path.Root("spec"), specVal)
		plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}

		resp := resource.ModifyPlanResponse{Plan: plan}
		r.ModifyPlan(ctx, resource.ModifyPlanRequest{
			Config: tfsdk.Config{Schema: schema.Schema, Raw: cfg.Raw},
			State:  state,
			Plan:   plan,
		}, &resp)
		if resp.Diagnostics.HasError() || len(resp.RequiresReplace) != 0 {
			t.Fatalf("imported WorkerVersion forced replacement or error: replace=%v diags=%v", resp.RequiresReplace, resp.Diagnostics)
		}
		if got := v1StringValue(ctx, resp.Plan, "private_input_nonce", &resp.Diagnostics); !got.IsNull() {
			t.Fatalf("imported WorkerVersion private_input_nonce = %v, want null", got)
		}
	})
}

func TestV1PlanValidatesNameClientReferenceAndOfferingRevision(t *testing.T) {
	ctx := t.Context()
	r := &v1Resource{def: v1FormByURLForTest(t, edgev1.ModuleWorkerURL)}
	schema := v1SchemaForTest(t, r)

	for _, tc := range []struct {
		name     string
		mutate   func(p *tfsdk.Plan)
		wantAttr string
	}{
		{
			name:     "invalid resource name",
			mutate:   func(p *tfsdk.Plan) { _ = p.SetAttribute(ctx, path.Root("name"), types.StringValue("-bad name!")) },
			wantAttr: "name",
		},
		{
			name: "overlong client_reference",
			mutate: func(p *tfsdk.Plan) {
				_ = p.SetAttribute(ctx, path.Root("client_reference"), types.StringValue(strings.Repeat("x", 129)))
			},
			wantAttr: "client_reference",
		},
		{
			name: "offering_revision without offering_id",
			mutate: func(p *tfsdk.Plan) {
				_ = p.SetAttribute(ctx, path.Root("offering_revision"), types.StringValue("rev-1"))
			},
			wantAttr: "offering_revision",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := v1PlanForTest(t, schema, "valid-name")
			tc.mutate(&plan)
			resp := resource.ModifyPlanResponse{Plan: plan}
			r.ModifyPlan(ctx, resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: schema.Schema, Raw: plan.Raw},
				Plan:   plan,
			}, &resp)
			if !resp.Diagnostics.HasError() {
				t.Fatalf("expected attribute error on %s, got none", tc.wantAttr)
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
