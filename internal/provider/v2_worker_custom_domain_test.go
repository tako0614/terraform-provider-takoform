package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
	"github.com/tako0614/terraform-provider-takoform/internal/intentv2"
)

func TestV2WorkerCustomDomainProtocolPlan(t *testing.T) {
	ctx := context.Background()
	r, schema := v2TestResource(t, nil, edgev2.WorkerCustomDomainURL)
	server := providerserver.NewProtocol6(New("5.0.0")())()
	dynamic := func(value tftypes.Value) *tfprotov6.DynamicValue {
		t.Helper()
		data, err := tfprotov6.NewDynamicValue(value.Type(), value)
		if err != nil {
			t.Fatal(err)
		}
		return &data
	}
	invalid := v2DomainPlan(t, r, schema, "*.example.net", "worker")
	validated, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{TypeName: r.def.typeName, Config: dynamic(invalid.Raw)})
	if err != nil || len(validated.Diagnostics) != 1 || validated.Diagnostics[0].Summary != "Invalid WorkerCustomDomain hostname" {
		t.Fatalf("malformed hostname accepted: diagnostics=%+v error=%v", validated, err)
	}

	prior := v2DomainPlan(t, r, schema, "API.Example.NET.", "worker")
	for _, tc := range []struct{ hostname, uid, replacement string }{
		{"API.Example.NET.", "worker", ""},
		{"api.example.net", "worker", ""},
		{"other.example.net", "worker", "hostname"},
		{"API.Example.NET.", "another-worker", "worker"},
	} {
		t.Run(tc.hostname+"/"+tc.uid, func(t *testing.T) {
			plan := v2DomainPlan(t, r, schema, tc.hostname, tc.uid)
			config := plan
			if diags := config.SetAttribute(ctx, path.Root("space"), types.StringNull()); diags.HasError() {
				t.Fatal(diags)
			}
			response, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
				TypeName: r.def.typeName, Config: dynamic(config.Raw), PriorState: dynamic(prior.Raw), ProposedNewState: dynamic(plan.Raw),
			})
			if err != nil || len(response.Diagnostics) != 0 {
				t.Fatalf("plan diagnostics=%+v error=%v", response, err)
			}
			if tc.replacement == "" {
				if len(response.RequiresReplace) != 0 {
					t.Fatalf("equivalent hostname required replacement: %v", response.RequiresReplace)
				}
				planned, err := response.PlannedState.Unmarshal(plan.Raw.Type())
				if err != nil {
					t.Fatal(err)
				}
				plannedState := tfsdk.Plan{Schema: schema.Schema, Raw: planned}
				var hostname types.String
				if diags := plannedState.GetAttribute(ctx, path.Root("spec").AtName("hostname"), &hostname); diags.HasError() || hostname.ValueString() != tc.hostname {
					t.Fatalf("authored plan was rewritten: %v", err)
				}
				return
			}
			want := tftypes.NewAttributePath().WithAttributeName("spec").WithAttributeName(tc.replacement)
			if tc.replacement == "worker" {
				want = want.WithAttributeName("resource_uid")
			}
			if len(response.RequiresReplace) != 1 || !response.RequiresReplace[0].Equal(want) {
				t.Fatalf("immutable input did not require replacement: got %v, want %v", response.RequiresReplace, want)
			}
		})
	}
}

func TestV2WorkerCustomDomainChangedDefaultSpaceRequiresReplacement(t *testing.T) {
	ctx := context.Background()
	r, schema := v2TestResource(t, &v2ProviderData{space: "new-space"}, edgev2.WorkerCustomDomainURL)
	prior := v2DomainPlan(t, r, schema, "API.Example.NET.", "worker")
	config := prior
	if diags := config.SetAttribute(ctx, path.Root("space"), types.StringNull()); diags.HasError() {
		t.Fatal(diags)
	}
	response := resource.ModifyPlanResponse{Plan: prior}
	r.ModifyPlan(ctx, resource.ModifyPlanRequest{
		Config: tfsdk.Config{Schema: schema.Schema, Raw: config.Raw},
		State:  tfsdk.State{Schema: schema.Schema, Raw: prior.Raw},
		Plan:   prior,
	}, &response)
	var plannedSpace types.String
	diags := response.Plan.GetAttribute(ctx, path.Root("space"), &plannedSpace)
	if response.Diagnostics.HasError() || diags.HasError() || plannedSpace.ValueString() != "new-space" ||
		len(response.RequiresReplace) != 1 || !response.RequiresReplace[0].Equal(path.Root("space")) {
		t.Fatalf("changed default Space was not replaced: plan space=%v replacement=%v diagnostics=%v", plannedSpace, response.RequiresReplace, response.Diagnostics)
	}
}

func TestV2WorkerCustomDomainRecoversOriginalCreateAndPreservesDesiredState(t *testing.T) {
	const form = edgev2.WorkerCustomDomainURL
	var mutations, operationReads atomic.Int32
	var wrongBinding, wrongWorker, wrongURL atomic.Bool
	var updated, absent atomic.Bool
	wrongBinding.Store(true)
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method != http.MethodGet {
			mutations.Add(1)
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == hostv2.DiscoveryPath:
			_ = json.NewEncoder(w).Encode(hostv2.Discovery{
				API: hostv2.APIVersion, BaseURL: server.URL + "/api/v2", Documentation: "https://host.example/docs",
				Authentication: hostv2.Authentication{Schemes: []string{"Bearer"}, Documentation: "https://host.example/auth"},
				Limits:         hostv2.Limits{MaxRequestBytes: 65536, MaxPageSize: 50, ReplayWindowSeconds: 3600},
			})
		case req.Method == http.MethodGet && req.URL.Path == "/api/v2/support":
			if req.URL.Query().Get("form") != form {
				t.Error("support checked a different Form")
			}
			_ = json.NewEncoder(w).Encode(hostv2.Support{Form: form, Supported: true, Operations: []string{"create", "read", "update", "delete"}})
		case req.Method == http.MethodPost && req.URL.Path == "/api/v2/resources":
			var create hostv2.CreateRequest
			if err := json.NewDecoder(req.Body).Decode(&create); err != nil || create.Spec["hostname"] != "api.example.net" || create.Form != form || create.Space != "prod" || create.PrivateInputs != nil || req.Header.Get("Idempotency-Key") == "" {
				t.Errorf("Create did not bind the canonical public request: %v", err)
			}
			v2WriteOperation(t, w, server.URL, "create", 1)
		case req.Method == http.MethodGet && req.URL.Path == "/api/v2/operations/op-1":
			operationReads.Add(1)
			v2WriteOperation(t, w, server.URL, "create", 1)
		case req.Method == http.MethodPut && req.URL.Path == "/api/v2/resources/uid-1":
			var update hostv2.UpdateRequest
			if err := json.NewDecoder(req.Body).Decode(&update); err != nil || update.Spec["hostname"] != "api.example.net" ||
				update.PrivateInputs != nil || req.Header.Get("Takoform-Expected-Generation") != "1" || req.Header.Get("Idempotency-Key") == "" {
				t.Errorf("Update did not retain exact canonical spec and generation: %v", err)
			}
			updated.Store(true)
			w.Header().Set("Location", server.URL+"/api/v2/operations/op-2")
			v2WriteOperationFor(w, "op-2", "uid-1", "update", 2, "succeeded", "complete")
		case req.Method == http.MethodGet && req.URL.Path == "/api/v2/operations/op-2":
			operationReads.Add(1)
			v2WriteOperationFor(w, "op-2", "uid-1", "update", 2, "succeeded", "complete")
		case req.Method == http.MethodDelete && req.URL.Path == "/api/v2/resources/uid-1":
			if req.Header.Get("Takoform-Expected-Generation") != "2" || req.Header.Get("Idempotency-Key") == "" {
				t.Error("Delete did not bind the exact UID and generation")
			}
			w.Header().Set("Location", server.URL+"/api/v2/operations/op-3")
			v2WriteOperationFor(w, "op-3", "uid-1", "delete", 3, "succeeded", "complete")
		case req.Method == http.MethodGet && req.URL.Path == "/api/v2/operations/op-3":
			operationReads.Add(1)
			v2WriteOperationFor(w, "op-3", "uid-1", "delete", 3, "succeeded", "complete")
		case req.Method == http.MethodGet && req.URL.Path == "/api/v2/resources/uid-1":
			if absent.Load() {
				v2WriteNotFound(w)
				return
			}
			hostname := "api.example.net"
			if wrongBinding.Load() {
				hostname = "foreign.example.net"
			}
			workerUID := "worker"
			if wrongWorker.Load() {
				workerUID = "foreign-worker"
			}
			address := "https://" + hostname + "/"
			if wrongURL.Load() {
				address = "http://" + hostname + "/"
			}
			generation, operation := int64(1), "op-1"
			if updated.Load() {
				generation, operation = 2, "op-2"
			}
			_ = json.NewEncoder(w).Encode(hostv2.Resource{
				UID: "uid-1", Name: "app", Space: "prod", Form: form, Generation: generation, Phase: "idle", LastOperation: operation,
				Spec:     map[string]any{"hostname": hostname, "worker": map[string]any{"resourceUid": workerUID}},
				Observed: map[string]any{},
				Output:   map[string]any{"hostname": hostname, "url": address},
			})
		default:
			t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer server.Close()
	r, schema := v2TestResource(t, v2TestData(t, server), form)
	ctx := context.Background()
	plan := v2DomainPlan(t, r, schema, "API.Example.NET.", "worker")
	create := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &create)
	var pendingURL, pendingHostname types.String
	create.State.GetAttribute(ctx, path.Root("url"), &pendingURL)
	create.State.GetAttribute(ctx, path.Root("hostname"), &pendingHostname)
	if !create.Diagnostics.HasError() || create.Diagnostics[0].Summary() != "Invalid Host WorkerCustomDomain binding" ||
		!pendingURL.IsNull() || !pendingHostname.IsNull() {
		t.Fatalf("foreign same-Operation domain was adopted: %v", create.Diagnostics)
	}
	history, err := r.data.store.Read(ctx, r.target("prod", "app"))
	if err != nil || len(history) != 1 || history[0].Status != intentv2.StatusAccepted {
		t.Fatalf("invalid output discarded original acceptance: %v (%v)", history, err)
	}

	wrongBinding.Store(false)
	changedSpelling := v2DomainPlan(t, r, schema, "Api.example.net", "worker")
	recovered := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: changedSpelling}, &recovered)
	if recovered.Diagnostics.HasError() || mutations.Load() != 1 || operationReads.Load() != 2 {
		t.Fatalf("original operation was not recovered exactly once: %v mutations=%d reads=%d", recovered.Diagnostics, mutations.Load(), operationReads.Load())
	}
	var authored, hostname, address types.String
	recovered.State.GetAttribute(ctx, path.Root("spec").AtName("hostname"), &authored)
	recovered.State.GetAttribute(ctx, path.Root("hostname"), &hostname)
	recovered.State.GetAttribute(ctx, path.Root("url"), &address)
	if authored.ValueString() != "Api.example.net" || hostname.ValueString() != "api.example.net" || address.ValueString() != "https://api.example.net/" {
		t.Fatalf("incorrect desired and observed projections: %v %v %v", authored, hostname, address)
	}
	completedRetry := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: changedSpelling}, &completedRetry)
	refreshed := resource.ReadResponse{}
	r.Read(ctx, resource.ReadRequest{State: recovered.State}, &refreshed)
	if completedRetry.Diagnostics.HasError() || refreshed.Diagnostics.HasError() || !completedRetry.State.Raw.Equal(recovered.State.Raw) ||
		!refreshed.State.Raw.Equal(recovered.State.Raw) || mutations.Load() != 1 || operationReads.Load() != 2 {
		t.Fatalf("completed recovery or refresh changed state or replayed: %v %v", completedRetry.Diagnostics, refreshed.Diagnostics)
	}
	for _, changed := range []tfsdk.Plan{
		v2DomainPlan(t, r, schema, "other.example.net", "worker"),
		v2DomainPlan(t, r, schema, "API.Example.NET.", "other-worker"),
	} {
		update := resource.UpdateResponse{State: recovered.State}
		r.Update(ctx, resource.UpdateRequest{State: recovered.State, Plan: changed}, &update)
		if !update.Diagnostics.HasError() || update.Diagnostics[0].Summary() != "Immutable WorkerCustomDomain spec changed" || mutations.Load() != 1 {
			t.Fatalf("changed immutable binding was sent for Update: %v, mutations=%d", update.Diagnostics, mutations.Load())
		}
	}
	update := resource.UpdateResponse{}
	r.Update(ctx, resource.UpdateRequest{State: recovered.State, Plan: plan}, &update)
	var afterUpdate, afterUpdateAddress types.String
	update.State.GetAttribute(ctx, path.Root("spec").AtName("hostname"), &afterUpdate)
	update.State.GetAttribute(ctx, path.Root("url"), &afterUpdateAddress)
	if update.Diagnostics.HasError() || mutations.Load() != 2 || operationReads.Load() != 3 ||
		afterUpdate.ValueString() != "API.Example.NET." || afterUpdateAddress != address {
		t.Fatalf("same-spec explicit update did not preserve desired spelling and address: %v", update.Diagnostics)
	}
	for _, tc := range []struct {
		name, diagnostic string
		invalid          *atomic.Bool
	}{
		{"foreign hostname", "Host WorkerCustomDomain address changed", &wrongBinding},
		{"foreign Worker UID", "Invalid Host WorkerCustomDomain binding", &wrongWorker},
		{"noncanonical HTTPS output", "Invalid Host WorkerCustomDomain output", &wrongURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.invalid.Store(true)
			defer tc.invalid.Store(false)
			refused := resource.DeleteResponse{State: update.State}
			r.Delete(ctx, resource.DeleteRequest{State: update.State}, &refused)
			history, err := r.data.store.Read(ctx, r.target("prod", "app"))
			if !refused.Diagnostics.HasError() || refused.Diagnostics[0].Summary() != tc.diagnostic ||
				!refused.State.Raw.Equal(update.State.Raw) || mutations.Load() != 2 || operationReads.Load() != 3 ||
				err != nil || len(history) != 2 || history[1].Status != intentv2.StatusApplied {
				t.Fatalf("Delete changed state or intent after invalid read: %v, mutations=%d, Operation reads=%d, ledger=%v", refused.Diagnostics, mutations.Load(), operationReads.Load(), err)
			}
		})
	}
	if t.Failed() {
		return
	}
	deletion := resource.DeleteResponse{State: update.State}
	r.Delete(ctx, resource.DeleteRequest{State: update.State}, &deletion)
	history, err = r.data.store.Read(ctx, r.target("prod", "app"))
	if !deletion.Diagnostics.HasError() || deletion.Diagnostics[0].Summary() != "v2 Delete absence unproven" ||
		deletion.State.Raw.IsNull() || mutations.Load() != 3 || operationReads.Load() != 4 ||
		err != nil || len(history) != 3 || history[2].Status != intentv2.StatusAccepted {
		t.Fatalf("Delete did not retain the accepted Operation until absence was known: %v, ledger=%v", deletion.Diagnostics, err)
	}
	absent.Store(true)
	reconciled := resource.ReadResponse{State: deletion.State}
	r.Read(ctx, resource.ReadRequest{State: deletion.State}, &reconciled)
	history, err = r.data.store.Read(ctx, r.target("prod", "app"))
	if reconciled.Diagnostics.HasError() || !reconciled.State.Raw.IsNull() || mutations.Load() != 3 ||
		operationReads.Load() != 5 || err != nil || len(history) != 3 || history[2].Status != intentv2.StatusDeleteConfirmed {
		t.Fatalf("Delete did not reconcile exact absence without a new mutation: %v, ledger=%v", reconciled.Diagnostics, err)
	}
}

func v2DomainPlan(t *testing.T, r *v2Resource, schema resource.SchemaResponse, hostname, uid string) tfsdk.Plan {
	t.Helper()
	ctx := context.Background()
	plan := v2TestPlan(t, schema, "app")
	if diags := plan.SetAttribute(ctx, path.Root("space"), types.StringValue("prod")); diags.HasError() {
		t.Fatal(diags)
	}
	spec, err := v2ObjectFromWire(ctx, r.def.spec, map[string]any{
		"hostname": hostname, "worker": map[string]any{"resourceUid": uid},
	})
	if err != nil {
		t.Fatal(err)
	}
	if diags := plan.SetAttribute(ctx, path.Root("spec"), spec); diags.HasError() {
		t.Fatal(diags)
	}
	return plan
}
