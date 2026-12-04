package provider

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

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
