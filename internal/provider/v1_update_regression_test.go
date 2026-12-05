package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

func TestV1FailedSpecUpdateProjectsConfirmedStateAndKeepsNonce(t *testing.T) {
	const now = "2026-12-04T10:00:00Z"
	form := edgev1.ContainerURL
	oldSpec := map[string]any{"image": "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64), "httpPort": 8080, "healthPath": "/", "workloadRevision": "r1", "environment": map[string]any{}, "requiredSensitiveVars": []any{"TOKEN"}, "outboundInternet": false}
	record := hostv1.Resource{UID: "container-uid", Name: "container", Form: form, Generation: 1, Phase: "idle", Spec: oldSpec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: oldSpec}, Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "create-op", CreatedAt: now}
	op := hostv1.Operation{ID: "update-op", ResourceUID: record.UID, Action: "update", Generation: 2, Status: "pending", Reconciling: true, Effect: "unknown", CreatedAt: now, UpdatedAt: now, Error: &hostv1.OperationError{Code: "apply_failed", Message: "deployment rejected"}}
	var put, poll, reads int
	transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "PUT /api/resources/container-uid":
			put++
			return v1HTTPResponse(http.StatusAccepted, mustV1JSON(t, op)), nil
		case "GET /api/operations/update-op":
			poll++
			op.Status, op.Reconciling, op.Effect = "failed", false, "partial"
			return v1HTTPResponse(http.StatusOK, mustV1JSON(t, op)), nil
		case "GET /api/resources/container-uid":
			reads++
			record.Generation = 2
			record.Phase = "error"
			record.LastOperation = op.ID
			record.LastError = &hostv1.ResourceError{Code: op.Error.Code, Message: op.Error.Message, Action: "update", Effect: op.Effect, At: now}
			// The failed desired spec is visible, while confirmed remains generation 1.
			record.Spec = map[string]any{"image": "ghcr.io/example/app@sha256:" + strings.Repeat("b", 64), "httpPort": 8080, "healthPath": "/", "workloadRevision": "r2", "environment": map[string]any{}, "requiredSensitiveVars": []any{"TOKEN"}, "outboundInternet": false}
			return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})
	data := v1ConfiguredDataForTest(t, &http.Client{Transport: transport})
	r, schema := v1ResourceForTest(t, data, form)
	ctx := t.Context()
	initial := v1PlanForTest(t, schema, "container")
	state := tfsdk.State{Schema: initial.Schema, Raw: initial.Raw}
	var initialDiags diag.Diagnostics
	if !r.writeCheckedResource(ctx, &state, record, &initialDiags) {
		t.Fatal(initialDiags)
	}
	confirmedSpec, err := v1SpecFromPlan(ctx, tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}, r.def)
	if err != nil {
		t.Fatal(err)
	}
	// The nonce is persisted from the last successful private-input update.
	if d := state.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringValue("nonce-1")); d.HasError() {
		t.Fatal(d)
	}
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	next := map[string]any{"image": "ghcr.io/example/app@sha256:" + strings.Repeat("b", 64), "httpPort": 8080, "healthPath": "/", "workloadRevision": "r2", "environment": map[string]any{}, "requiredSensitiveVars": []any{"TOKEN"}, "outboundInternet": false}
	nextValue, err := v1StateSpec(ctx, r.def, next)
	if err != nil {
		t.Fatal(err)
	}
	if d := plan.SetAttribute(ctx, path.Root("spec"), nextValue); d.HasError() {
		t.Fatal(d)
	}
	var response resource.UpdateResponse
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("failed operation returned no diagnostic")
	}
	gotSpec, err := v1SpecFromPlan(ctx, tfsdk.Plan{Schema: response.State.Schema, Raw: response.State.Raw}, r.def)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotSpec, confirmedSpec) {
		t.Fatalf("failed update projected spec %#v, want confirmed %#v", gotSpec, confirmedSpec)
	}
	if got := v1ReadGeneration(ctx, response.State, &response.Diagnostics); got != 2 {
		t.Fatalf("generation = %d, want 2; diagnostics=%v", got, response.Diagnostics)
	}
	phase := v1StringValue(ctx, response.State, "phase", &response.Diagnostics)
	nonce := v1StringValue(ctx, response.State, "private_input_nonce", &response.Diagnostics)
	lastOp := v1StringValue(ctx, response.State, "last_operation", &response.Diagnostics)
	if phase.ValueString() != "error" || nonce.ValueString() != "nonce-1" || lastOp.ValueString() != op.ID {
		t.Fatalf("failure metadata phase=%q nonce=%q operation=%q", phase.ValueString(), nonce.ValueString(), lastOp.ValueString())
	}
	if put != 1 || poll != 1 || reads != 1 {
		t.Fatalf("requests: PUT=%d polls=%d reads=%d", put, poll, reads)
	}
	// A subsequent plan must still see the unapplied configuration as drift.
	prior := tfsdk.Plan{Schema: response.State.Schema, Raw: response.State.Raw}
	priorSpec, _ := v1SpecFromPlan(ctx, prior, r.def)
	if reflect.DeepEqual(priorSpec, next) {
		t.Fatal("failed update erased the pending spec drift")
	}
}

func mustV1JSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestV1FreeOfferingPreservesExplicitAllowanceAndDoesNotUseDefault(t *testing.T) {
	const form = edgev1.AtLeastOnceQueueURL
	discovery := strings.TrimSuffix(v1TestDiscovery, "}") + `,"settlement":{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://host.example/terms","reconcileLimitSeconds":30,"usageDelayLimitSeconds":30,"paymentMethods":[]}}`
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, discovery), nil
		case "GET /api/offerings/free-plan/revisions/rev-1":
			return v1HTTPResponse(http.StatusOK, `{"id":"free-plan","revision":"rev-1","form":"`+form+`","pricing":"free","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})}
	data := v1ConfiguredDataForTest(t, client)
	data.settlementAllowanceID = "provider-default"
	r, _ := v1ResourceForTest(t, data, form)
	for _, tc := range []struct {
		name, allowance string
		wantAllowance   *string
	}{
		{name: "explicit allowance", allowance: "configured-explicit", wantAllowance: ptrV1String("configured-explicit")},
		{name: "detached allowance", allowance: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settlement, err := r.resolveSettlement(t.Context(), v1BillingBinding{id: "free-plan", revision: "rev-1", allowance: tc.allowance}, v1BillingBinding{})
			if err != nil {
				t.Fatalf("resolve free Offering: %v", err)
			}
			if !reflect.DeepEqual(settlement.AllowanceID, tc.wantAllowance) {
				t.Fatalf("resolved Allowance = %v, want %v", settlement.AllowanceID, tc.wantAllowance)
			}
		})
	}
}

func ptrV1String(value string) *string { return &value }

func TestV1FreeOfferingRemovalPlansAndDetachesAllowance(t *testing.T) {
	const form = edgev1.ModuleWorkerURL
	for _, clear := range []types.String{types.StringNull(), types.StringValue("")} {
		t.Run(clear.String(), func(t *testing.T) {
			discovery := strings.TrimSuffix(v1TestDiscovery, "}") + `,"settlement":{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://host.example/terms","reconcileLimitSeconds":30,"usageDelayLimitSeconds":30,"paymentMethods":[]}}`
			spec := map[string]any{}
			record := hostv1.Resource{UID: "worker-uid", Name: "worker", Form: form, Generation: 1, Phase: "idle",
				Spec: spec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec}, Observed: spec, Output: spec,
				LastOperation: "create-op", CreatedAt: "2026-12-04T10:00:00Z",
				Billing: &hostv1.ResourceBilling{Offering: hostv1.OfferingRef{ID: "free-plan", Revision: "rev-1"}, AllowanceID: ptrV1String("old-allowance"), ExitGraceSeconds: 30}}
			var writes int
			client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET " + hostv1.DiscoveryPath:
					return v1HTTPResponse(http.StatusOK, discovery), nil
				case "GET /api/offerings/free-plan/revisions/rev-1":
					return v1HTTPResponse(http.StatusOK, `{"id":"free-plan","revision":"rev-1","form":"`+form+`","pricing":"free","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
				case "POST /api/resources/worker-uid/billing":
					writes++
					var input hostv1.UpdateResourceBillingRequest
					if err := json.NewDecoder(req.Body).Decode(&input); err != nil || input.AllowanceID != nil || input.Offering == nil || *input.Offering != record.Billing.Offering {
						t.Fatalf("expected same Offering and no Allowance, got %+v (%v)", input, err)
					}
					record.Generation++
					record.Billing.AllowanceID = nil
					return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
				default:
					t.Fatalf("unexpected request %s %s", req.Method, req.URL)
					return nil, nil
				}
			})}
			data := v1ConfiguredDataForTest(t, client)
			data.settlementAllowanceID = "provider-default"
			r, schema := v1ResourceForTest(t, data, form)
			ctx := t.Context()
			state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
			var initDiags diag.Diagnostics
			if !r.writeCheckedResource(ctx, &state, record, &initDiags) {
				t.Fatal(initDiags)
			}
			proposed := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
			if !clear.IsNull() {
				if d := proposed.SetAttribute(ctx, path.Root("allowance_id"), clear); d.HasError() {
					t.Fatal(d)
				}
			}
			// Terraform can propose the exact prior state when an
			// Optional+Computed allowance is removed from configuration.
			configured := tfsdk.State{Schema: state.Schema, Raw: state.Raw}
			if d := configured.SetAttribute(ctx, path.Root("allowance_id"), clear); d.HasError() {
				t.Fatal(d)
			}
			config := tfsdk.Config{Schema: state.Schema, Raw: configured.Raw}
			plan := resource.ModifyPlanResponse{Plan: proposed}
			r.ModifyPlan(ctx, resource.ModifyPlanRequest{Config: config, State: state, Plan: proposed}, &plan)
			if got := v1StringValue(ctx, plan.Plan, "allowance_id", &plan.Diagnostics); plan.Diagnostics.HasError() || !got.Equal(clear) {
				t.Fatalf("planned cleared Allowance = %v, want %v; diagnostics=%v", got, clear, plan.Diagnostics)
			}
			var updated resource.UpdateResponse
			r.Update(ctx, resource.UpdateRequest{Config: config, State: state, Plan: plan.Plan}, &updated)
			if got := v1StringValue(ctx, updated.State, "allowance_id", &updated.Diagnostics); updated.Diagnostics.HasError() || !got.Equal(clear) || writes != 1 {
				t.Fatalf("detached state allowance = %v, want %v; writes=%d diagnostics=%v", got, clear, writes, updated.Diagnostics)
			}
		})
	}
}

func TestV1BillingReturnedMismatchAbortsCombinedSpecUpdate(t *testing.T) {
	const form = edgev1.AtLeastOnceQueueURL
	discovery := strings.TrimSuffix(v1TestDiscovery, "}") + `,"settlement":{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://host.example/terms","reconcileLimitSeconds":30,"usageDelayLimitSeconds":30,"paymentMethods":[]}}`
	var billingWrites, specWrites int
	allowance := "allowance-returned"
	record := hostv1.Resource{UID: "queue-uid", Name: "queue", Form: form, Generation: 1, Phase: "idle", Spec: map[string]any{"messageRetentionSeconds": 3600}, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{"messageRetentionSeconds": 3600}}, Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "create-op", CreatedAt: "2026-12-04T10:00:00Z", Billing: &hostv1.ResourceBilling{Offering: hostv1.OfferingRef{ID: "queue-plan", Revision: "rev-1"}, AllowanceID: ptrV1String("allowance-old"), ExitGraceSeconds: 30}}
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, discovery), nil
		case "GET /api/offerings/queue-plan/revisions/rev-1":
			return v1HTTPResponse(http.StatusOK, `{"id":"queue-plan","revision":"rev-1","form":"`+form+`","pricing":"metered","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
		case "POST /api/resources/queue-uid/billing":
			billingWrites++
			record.Generation = 2
			record.Billing.AllowanceID = &allowance
			record.Billing.ExitGraceSeconds = 30
			return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
		case "PUT /api/resources/queue-uid":
			specWrites++
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})}
	data := v1ConfiguredDataForTest(t, client)
	r, schema := v1ResourceForTest(t, data, form)
	ctx := t.Context()
	initial := v1PlanForTest(t, schema, "queue")
	state := tfsdk.State{Schema: initial.Schema, Raw: initial.Raw}
	var initDiags diag.Diagnostics
	if !r.writeCheckedResource(ctx, &state, record, &initDiags) {
		t.Fatal(initDiags)
	}
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	if d := plan.SetAttribute(ctx, path.Root("allowance_id"), types.StringValue("allowance-requested")); d.HasError() {
		t.Fatal(d)
	}
	nextSpec, err := v1StateSpec(ctx, r.def, map[string]any{"messageRetentionSeconds": 7200})
	if err != nil {
		t.Fatal(err)
	}
	if d := plan.SetAttribute(ctx, path.Root("spec"), nextSpec); d.HasError() {
		t.Fatal(d)
	}
	var response resource.UpdateResponse
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("Host-returned billing mismatch did not produce a diagnostic")
	}
	if billingWrites != 1 || specWrites != 0 {
		t.Fatalf("writes after billing mismatch = %d billing, %d spec; want POST first and abort PUT", billingWrites, specWrites)
	}
	if got := v1ReadGeneration(ctx, response.State, &response.Diagnostics); got != 2 {
		t.Fatalf("returned generation = %d, want 2; diagnostics=%v", got, response.Diagnostics)
	}
	if got := v1ReadBilling(ctx, response.State, &response.Diagnostics).allowance; got != allowance {
		t.Fatalf("saved Host-returned allowance = %q, want %q", got, allowance)
	}
}

func TestV1StandaloneBillingReturnedMismatchSavesHostState(t *testing.T) {
	const form = edgev1.AtLeastOnceQueueURL
	discovery := strings.TrimSuffix(v1TestDiscovery, "}") + `,"settlement":{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://host.example/terms","reconcileLimitSeconds":30,"usageDelayLimitSeconds":30,"paymentMethods":[]}}`
	allowance := "allowance-returned"
	var billingWrites int
	record := hostv1.Resource{UID: "queue-uid", Name: "queue", Form: form, Generation: 1, Phase: "idle", Spec: map[string]any{"messageRetentionSeconds": 3600}, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{"messageRetentionSeconds": 3600}}, Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "create-op", CreatedAt: "2026-12-04T10:00:00Z", Billing: &hostv1.ResourceBilling{Offering: hostv1.OfferingRef{ID: "queue-plan", Revision: "rev-1"}, AllowanceID: ptrV1String("allowance-old"), ExitGraceSeconds: 30}}
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, discovery), nil
		case "GET /api/offerings/queue-plan/revisions/rev-1":
			return v1HTTPResponse(http.StatusOK, `{"id":"queue-plan","revision":"rev-1","form":"`+form+`","pricing":"metered","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
		case "POST /api/resources/queue-uid/billing":
			billingWrites++
			record.Generation = 2
			record.Billing.AllowanceID = &allowance
			return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})}
	data := v1ConfiguredDataForTest(t, client)
	r, schema := v1ResourceForTest(t, data, form)
	ctx := t.Context()
	initial := v1PlanForTest(t, schema, "queue")
	state := tfsdk.State{Schema: initial.Schema, Raw: initial.Raw}
	var initDiags diag.Diagnostics
	if !r.writeCheckedResource(ctx, &state, record, &initDiags) {
		t.Fatal(initDiags)
	}
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	if d := plan.SetAttribute(ctx, path.Root("allowance_id"), types.StringValue("allowance-requested")); d.HasError() {
		t.Fatal(d)
	}
	var response resource.UpdateResponse
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &response)
	if !response.Diagnostics.HasError() || billingWrites != 1 {
		t.Fatalf("billing mismatch result diagnostics=%v writes=%d", response.Diagnostics, billingWrites)
	}
	if got := v1ReadGeneration(ctx, response.State, &response.Diagnostics); got != 2 {
		t.Fatalf("saved returned generation=%d, want 2; diagnostics=%v", got, response.Diagnostics)
	}
	if got := v1ReadBilling(ctx, response.State, &response.Diagnostics).allowance; got != allowance {
		t.Fatalf("saved returned allowance=%q, want %q", got, allowance)
	}
}

func TestV1ContainerShrinkSensitiveVarsToSubsetSucceedsWithoutRuntimeInputs(t *testing.T) {
	const (
		form = edgev1.ContainerURL
		now  = "2026-12-04T10:00:00Z"
	)
	oldSpec := map[string]any{
		"image": "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
		"healthPath": "/health", "workloadRevision": "r1",
		"environment": map[string]any{}, "requiredSensitiveVars": []any{"KEY_A", "KEY_B"}, "outboundInternet": false,
	}
	nextSpec := map[string]any{
		"image": "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
		"healthPath": "/health", "workloadRevision": "r2",
		"environment": map[string]any{}, "requiredSensitiveVars": []any{"KEY_A"}, "outboundInternet": false,
	}
	record := hostv1.Resource{
		UID: "c-1", Name: "app", Form: form, Generation: 1, Phase: "idle",
		Spec: oldSpec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: oldSpec},
		Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
	}
	var puts int
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "PUT /api/resources/c-1":
			puts++
			var body map[string]json.RawMessage
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if _, hasPrivate := body["privateInputs"]; hasPrivate {
				t.Error("subset shrink unexpectedly sent privateInputs")
			}
			return v1HTTPResponse(http.StatusOK, mustV1JSON(t, hostv1.Operation{
				ID: "op-2", ResourceUID: "c-1", Action: "update", Generation: 2,
				Status: "succeeded", Reconciling: false, Effect: "complete", CreatedAt: now, UpdatedAt: now,
			})), nil
		case "GET /api/resources/c-1":
			record.Generation = 2
			record.Spec = nextSpec
			record.Confirmed = &hostv1.ConfirmedState{Generation: 2, Spec: nextSpec}
			record.LastOperation = "op-2"
			return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
			return nil, nil
		}
	})}
	// No runtime_input_nonce and no runtime_inputs on provider!
	data := v1ConfiguredDataForTest(t, client)
	r, schema := v1ResourceForTest(t, data, form)
	ctx := t.Context()
	state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
	var initDiags diag.Diagnostics
	if !r.writeCheckedResource(ctx, &state, record, &initDiags) {
		t.Fatal(initDiags)
	}
	if d := state.SetAttribute(ctx, path.Root("private_input_nonce"), types.StringValue("nonce-1")); d.HasError() {
		t.Fatal(d)
	}
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	nextVal, err := v1StateSpec(ctx, r.def, nextSpec)
	if err != nil {
		t.Fatal(err)
	}
	if d := plan.SetAttribute(ctx, path.Root("spec"), nextVal); d.HasError() {
		t.Fatal(d)
	}
	var resp resource.UpdateResponse
	r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &resp)
	if resp.Diagnostics.HasError() || puts != 1 {
		t.Fatalf("subset shrink failed: puts=%d diags=%v", puts, resp.Diagnostics)
	}
	if got := v1ReadGeneration(ctx, resp.State, &resp.Diagnostics); got != 2 {
		t.Fatalf("generation = %d, want 2", got)
	}

	// Adding a brand new var ("KEY_C") without runtime_inputs must still fail closed!
	addSpec := map[string]any{
		"image": "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
		"healthPath": "/health", "workloadRevision": "r3",
		"environment": map[string]any{}, "requiredSensitiveVars": []any{"KEY_A", "KEY_C"}, "outboundInternet": false,
	}
	addVal, err := v1StateSpec(ctx, r.def, addSpec)
	if err != nil {
		t.Fatal(err)
	}
	addPlan := tfsdk.Plan{Schema: resp.State.Schema, Raw: resp.State.Raw}
	_ = addPlan.SetAttribute(ctx, path.Root("spec"), addVal)
	var addResp resource.UpdateResponse
	r.Update(ctx, resource.UpdateRequest{State: resp.State, Plan: addPlan}, &addResp)
	if !addResp.Diagnostics.HasError() || puts != 1 {
		t.Fatalf("adding new sensitive var without runtime_inputs must fail closed: puts=%d diags=%v", puts, addResp.Diagnostics)
	}
}

func TestV1WaitForOperationRetriesTransient502504AndTransport(t *testing.T) {
	const now = "2026-12-04T10:00:00Z"
	var polls int
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "/api/operations/op-1":
			polls++
			switch polls {
			case 1:
				return v1HTTPResponse(http.StatusBadGateway, ""), nil
			case 2:
				return v1HTTPResponse(http.StatusGatewayTimeout, ""), nil
			case 3:
				return nil, errors.New("temporary reset by peer")
			default:
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, hostv1.Operation{
					ID: "op-1", ResourceUID: "res-1", Action: "update", Generation: 2,
					Status: "succeeded", Reconciling: false, Effect: "complete", CreatedAt: now, UpdatedAt: now,
				})), nil
			}
		default:
			t.Fatalf("unexpected request %s %s", req.Method, req.URL)
			return nil, nil
		}
	})}
	data := v1ConfiguredDataForTest(t, client)
	r, _ := v1ResourceForTest(t, data, edgev1.ModuleWorkerURL)
	op, err := r.waitForOperation(t.Context(), hostv1.Operation{
		ID: "op-1", ResourceUID: "res-1", Action: "update", Generation: 2,
		Status: "pending", Reconciling: false, Effect: "none", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil || op.Status != "succeeded" || polls != 4 {
		t.Fatalf("waitForOperation transient recovery: op=%+v err=%v polls=%d", op, err, polls)
	}
}

func TestV1DeleteTimeoutAndFailedMutationMetadataPersistence(t *testing.T) {
	const (
		form = edgev1.AtLeastOnceQueueURL
		now  = "2026-12-04T10:00:00Z"
	)
	spec := map[string]any{"messageRetentionSeconds": 3600}
	baseRecord := hostv1.Resource{
		UID: "q-1", Name: "queue", Form: form, Generation: 1, Phase: "idle",
		Spec: spec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec},
		Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
	}

	t.Run("Delete poll failure persists refreshed record when GetResource succeeds", func(t *testing.T) {
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "DELETE /api/resources/q-1":
				return v1HTTPResponse(http.StatusAccepted, mustV1JSON(t, hostv1.Operation{
					ID: "del-op", ResourceUID: "q-1", Action: "delete", Generation: 2,
					Status: "pending", Reconciling: false, Effect: "none", CreatedAt: now, UpdatedAt: now,
				})), nil
			case "GET /api/operations/del-op":
				return v1HTTPResponse(http.StatusInternalServerError, ""), nil
			case "GET /api/resources/q-1":
				refreshed := baseRecord
				refreshed.Generation = 2
				refreshed.Phase = "deleting"
				refreshed.LastOperation = "del-op"
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, refreshed)), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		data := v1ConfiguredDataForTest(t, client)
		r, schema := v1ResourceForTest(t, data, form)
		ctx := t.Context()
		state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
		var initDiags diag.Diagnostics
		if !r.writeCheckedResource(ctx, &state, baseRecord, &initDiags) {
			t.Fatal(initDiags)
		}
		var resp resource.DeleteResponse
		r.Delete(ctx, resource.DeleteRequest{State: state}, &resp)
		if !resp.Diagnostics.HasError() || resp.State.Raw.IsNull() {
			t.Fatalf("expected error with preserved refreshed state: null=%t diags=%v", resp.State.Raw.IsNull(), resp.Diagnostics)
		}
		if got := v1ReadGeneration(ctx, resp.State, &resp.Diagnostics); got != 2 {
			t.Fatalf("generation = %d, want 2", got)
		}
		if got := v1StringValue(ctx, resp.State, "phase", &resp.Diagnostics).ValueString(); got != "deleting" {
			t.Fatalf("phase = %q, want deleting", got)
		}
		if got := v1StringValue(ctx, resp.State, "last_operation", &resp.Diagnostics).ValueString(); got != "del-op" {
			t.Fatalf("last_operation = %q, want del-op", got)
		}
	})

	t.Run("failed Update and Delete set generation, phase=error, and last_operation when GetResource fails", func(t *testing.T) {
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "PUT /api/resources/q-1":
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, hostv1.Operation{
					ID: "upd-fail-op", ResourceUID: "q-1", Action: "update", Generation: 2,
					Status: "failed", Reconciling: false, Effect: "partial", CreatedAt: now, UpdatedAt: now,
					Error: &hostv1.OperationError{Code: "execution_failed", Message: "update boom"},
				})), nil
			case "DELETE /api/resources/q-1":
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, hostv1.Operation{
					ID: "del-fail-op", ResourceUID: "q-1", Action: "delete", Generation: 3,
					Status: "failed", Reconciling: false, Effect: "partial", CreatedAt: now, UpdatedAt: now,
					Error: &hostv1.OperationError{Code: "execution_failed", Message: "delete boom"},
				})), nil
			case "GET /api/resources/q-1":
				return v1HTTPResponse(http.StatusInternalServerError, ""), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		data := v1ConfiguredDataForTest(t, client)
		r, schema := v1ResourceForTest(t, data, form)
		ctx := t.Context()
		state := tfsdk.State{Schema: schema.Schema, Raw: v1RawResource(t, schema, nil)}
		var initDiags diag.Diagnostics
		if !r.writeCheckedResource(ctx, &state, baseRecord, &initDiags) {
			t.Fatal(initDiags)
		}
		nextVal, _ := v1StateSpec(ctx, r.def, map[string]any{"messageRetentionSeconds": 7200})
		plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
		_ = plan.SetAttribute(ctx, path.Root("spec"), nextVal)

		var updResp resource.UpdateResponse
		r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &updResp)
		if !updResp.Diagnostics.HasError() {
			t.Fatal("expected failed Update error")
		}
		if got := v1ReadGeneration(ctx, updResp.State, &updResp.Diagnostics); got != 2 {
			t.Fatalf("failed Update generation = %d, want 2", got)
		}
		if got := v1StringValue(ctx, updResp.State, "phase", &updResp.Diagnostics).ValueString(); got != "error" {
			t.Fatalf("failed Update phase = %q, want error", got)
		}
		if got := v1StringValue(ctx, updResp.State, "last_operation", &updResp.Diagnostics).ValueString(); got != "upd-fail-op" {
			t.Fatalf("failed Update last_operation = %q, want upd-fail-op", got)
		}

		var delResp resource.DeleteResponse
		r.Delete(ctx, resource.DeleteRequest{State: updResp.State}, &delResp)
		if !delResp.Diagnostics.HasError() {
			t.Fatal("expected failed Delete error")
		}
		if got := v1ReadGeneration(ctx, delResp.State, &delResp.Diagnostics); got != 3 {
			t.Fatalf("failed Delete generation = %d, want 3", got)
		}
		if got := v1StringValue(ctx, delResp.State, "phase", &delResp.Diagnostics).ValueString(); got != "error" {
			t.Fatalf("failed Delete phase = %q, want error", got)
		}
		if got := v1StringValue(ctx, delResp.State, "last_operation", &delResp.Diagnostics).ValueString(); got != "del-fail-op" {
			t.Fatalf("failed Delete last_operation = %q, want del-fail-op", got)
		}
	})
}

func TestV1SingleFlightPanicCleansUpAndUnblocksWaiters(t *testing.T) {
	firstStarted := make(chan struct{})
	releasePanic := make(chan struct{})
	var offeringAttempts int
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "/api/offerings/plan-1/revisions/rev-1":
			offeringAttempts++
			if offeringAttempts == 1 {
				close(firstStarted)
				<-releasePanic
				panic("simulated transport panic")
			}
			return v1HTTPResponse(http.StatusOK, `{"id":"plan-1","revision":"rev-1","form":"`+edgev1.ModuleWorkerURL+`","pricing":"free","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
		default:
			return v1HTTPResponse(http.StatusNotFound, `{}`), nil
		}
	})}
	data := v1ConfiguredDataForTest(t, client)

	var wg sync.WaitGroup
	panicCaught := make(chan any, 1)
	waiterErr := make(chan error, 1)

	wg.Go(func() {
		defer func() { panicCaught <- recover() }()
		_, _ = data.getOfferingRevision(t.Context(), "plan-1", "rev-1")
	})
	<-firstStarted
	wg.Go(func() {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		_, err := data.getOfferingRevision(ctx, "plan-1", "rev-1")
		waiterErr <- err
	})
	// Give the waiter a moment to attach to the in-flight entry.
	time.Sleep(20 * time.Millisecond)
	close(releasePanic)
	wg.Wait()

	if recovered := <-panicCaught; recovered != "simulated transport panic" {
		t.Fatalf("expected leader panic, got %v", recovered)
	}
	if err := <-waiterErr; err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter should receive abort error rather than deadlocking: %v", err)
	}
	// Subsequent call succeeds because the stale flight entry was deleted!
	offering, err := data.getOfferingRevision(t.Context(), "plan-1", "rev-1")
	if err != nil || offering.ID != "plan-1" {
		t.Fatalf("subsequent getOfferingRevision after panic failed: %+v, %v", offering, err)
	}
}
