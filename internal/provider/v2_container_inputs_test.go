package provider

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
	"github.com/tako0614/terraform-provider-takoform/internal/intentv2"
	"github.com/tako0614/terraform-provider-takoform/internal/privateinputsv2"
)

func TestV2ContainerInputSourcesRemainFormBound(t *testing.T) {
	ctx := context.Background()
	t.Setenv(privateinputsv2.EnvironmentVariable, `{"prod":{"app":{"API_TOKEN":"worker-test-value"}}}`)
	t.Setenv(privateinputsv2.ContainerEnvironmentVariable, `{"https://host.example/v2":{"scope":{"prod":{"app":{"API_TOKEN":"container-test-value"}}}}}`)
	names := []string{"API_TOKEN"}
	data := &v2ProviderData{space: "prod", hostAPIRoot: "https://host.example/v2", storeID: "scope"}
	worker := &v2Resource{def: v2FormDef{form: edgev2.WorkerVersionURL}, data: data}
	container := &v2Resource{def: v2FormDef{form: edgev2.ContainerURL}, data: data}
	for _, item := range []struct {
		resource *v2Resource
		want     string
	}{{worker, "worker-test-value"}, {container, "container-test-value"}} {
		selected, present, err := item.resource.selectedPrivateInputs("prod", "app", names)
		if err != nil || !present || selected[names[0]] != item.want {
			t.Fatal("a process-local source crossed the Form boundary")
		}
	}
	if err := os.Unsetenv(privateinputsv2.EnvironmentVariable); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"API_TOKEN": "ephemeral-test-value"}
	attr, diags := types.MapValueFrom(ctx, types.StringType, values)
	if diags.HasError() {
		t.Fatal(diags)
	}
	cfg := v2ProviderConfig{
		Space: types.StringValue("prod"), RuntimeInputResource: types.StringValue("app"),
		RuntimeInputNonce: types.StringValue("AAAAAAAAAAAAAAAAAAAAAA"), RuntimeInputs: attr,
	}
	name, selected, err := v2RuntimeInputConfiguration(cfg)
	if err != nil || name != "app" {
		t.Fatal("a Container process source for another alias blocked the retained WorkerVersion selector")
	}
	data.runtimeInputResource, data.runtimeInputs = name, selected
	if _, present, err := container.selectedPrivateInputs("prod", "app", names); err != nil || present {
		t.Fatal("Container accepted the implicit WorkerVersion source")
	}
	cfg.RuntimeInputFormURL = types.StringValue(edgev2.ContainerURL)
	if _, _, err := v2RuntimeInputConfiguration(cfg); err == nil {
		t.Fatal("mixed Container process-local and ephemeral sources were accepted")
	}
	if err := os.Unsetenv(privateinputsv2.ContainerEnvironmentVariable); err != nil {
		t.Fatal(err)
	}
	t.Setenv(privateinputsv2.EnvironmentVariable, `{"prod":{"app":{"API_TOKEN":"worker-test-value"}}}`)
	name, selected, err = v2RuntimeInputConfiguration(cfg)
	if err != nil || name != "app" || !maps.Equal(values, selected) {
		t.Fatal("explicit Container selector was refused")
	}
	data.runtimeInputFormURL, data.runtimeInputs = edgev2.ContainerURL, selected
	if _, present, err := worker.selectedPrivateInputs("prod", "app", names); err != nil || present {
		t.Fatal("WorkerVersion accepted the Container source")
	}
	for _, target := range [][2]string{{"other", "app"}, {"prod", "other"}} {
		if _, present, err := container.selectedPrivateInputs(target[0], target[1], names); err != nil || present {
			t.Fatal("Container accepted a different target")
		}
	}
	cfg.RuntimeInputFormURL = types.StringValue(strings.Replace(edgev2.ContainerURL, "0.2.0", "0.1.0", 1))
	if _, _, err := v2RuntimeInputConfiguration(cfg); err == nil {
		t.Fatal("historical Form accepted for runtime input selection")
	}
}

func TestV2ContainerStaleUpdateUsesOnlyExactAcceptedFence(t *testing.T) {
	identity := v2Identity{form: edgev2.ContainerURL, uid: "uid-1", generation: 4}
	accepted := intentv2.Intent{
		Form: edgev2.ContainerURL, UID: "uid-1", OperationUID: "uid-1", Generation: "4", OperationGeneration: 5, OperationID: "op-5",
		Action: intentv2.ActionUpdate, Status: intentv2.StatusAccepted, PrivateInputNames: []string{"API_TOKEN"},
	}
	if !v2ContainerContinuationMatches(identity, []intentv2.Intent{accepted}) {
		t.Fatal("an exact pre-update state cannot continue the accepted Update")
	}
	completed := accepted
	completed.Status = intentv2.StatusApplied
	if !v2ContainerContinuationMatches(identity, []intentv2.Intent{completed}) {
		t.Fatal("a saved continuation cannot observe the original terminal Update")
	}
	for _, mutate := range []func(*intentv2.Intent){
		func(intent *intentv2.Intent) { intent.Generation = "3" },
		func(intent *intentv2.Intent) { intent.OperationUID = "other-uid" },
		func(intent *intentv2.Intent) { intent.Action = intentv2.ActionCreate },
		func(intent *intentv2.Intent) { intent.PrivateInputNames = nil },
		func(intent *intentv2.Intent) { intent.Status = intentv2.StatusClaimed },
	} {
		changed := accepted
		mutate(&changed)
		if v2ContainerContinuationMatches(identity, []intentv2.Intent{changed}) {
			t.Fatal("a changed pre-update fence permitted continuation")
		}
	}
}

func TestV2ContainerContinuationRejectsInvalidAdvertisement(t *testing.T) {
	for _, advertised := range [][]string{
		nil, {}, {""}, {"API_TOKEN", "API_TOKEN"}, {"FOREIGN_TOKEN"},
	} {
		op := hostv2.Operation{Effect: "none", InputRequired: &hostv2.InputRequired{Names: advertised}}
		if v2ContainerContinuationNamesMatch(op, []string{"API_TOKEN", "OTHER_TOKEN"}) {
			t.Fatal("invalid input advertisement permitted continuation")
		}
	}
}

func TestV2ContainerCreateInputRecoveryAndUpdate(t *testing.T) {
	const form, secret = edgev2.ContainerURL, "synthetic-container-only-value"
	ctx := context.Background()
	var posts, updates, continuations, requests atomic.Int32
	var allowInputs, validSubset, resumed, uncertain, malformedSpec, malformedOutput atomic.Bool
	var server *httptest.Server
	configured := map[string]any{
		"image": "registry.example/app@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
		"healthPath": "/health", "workloadRevision": "first",
		"environment": map[string]string{"APP_MODE": "fixture"}, "requiredSensitiveVars": []string{"API_TOKEN", "OTHER_TOKEN"},
	}
	values := map[string]string{"API_TOKEN": secret, "OTHER_TOKEN": "secondary-input"}
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case request.Method == http.MethodGet && request.URL.Path == hostv2.DiscoveryPath:
			_ = json.NewEncoder(w).Encode(hostv2.Discovery{
				API: hostv2.APIVersion, BaseURL: server.URL + "/api/v2", Documentation: "https://host.example/docs",
				Authentication: hostv2.Authentication{Schemes: []string{"Bearer"}, Documentation: "https://host.example/auth"},
				Capabilities:   hostv2.Capabilities{PrivateInputs: true},
				Limits:         hostv2.Limits{MaxRequestBytes: 131072, MaxPageSize: 50, ReplayWindowSeconds: 3600},
			})
		case request.Method == http.MethodGet && request.URL.Path == "/api/v2/support":
			if request.URL.Query().Get("form") != form {
				t.Error("support checked a different Form")
			}
			_ = json.NewEncoder(w).Encode(hostv2.Support{Form: form, Supported: true, PrivateInputs: allowInputs.Load(),
				Operations: []string{"create", "read", "update", "delete"}})
		case request.Method == http.MethodPost && request.URL.Path == "/api/v2/resources":
			posts.Add(1)
			var create hostv2.CreateRequest
			err := json.NewDecoder(request.Body).Decode(&create)
			if create.Name == "app-unknown" {
				if err != nil || create.Form != form || create.Space != "prod" || create.PrivateInputs != nil ||
					request.Header.Get("Idempotency-Key") == "" {
					t.Error("secret-free Create did not preserve the exact public request")
				}
				http.Error(w, "synthetic lost acknowledgment", http.StatusServiceUnavailable)
				return
			}
			if err != nil || create.Form != form || create.Space != "prod" || create.Name != "app" ||
				create.PrivateInputs == nil || !maps.Equal(*create.PrivateInputs, values) || request.Header.Get("Idempotency-Key") == "" {
				t.Error("Create did not send the exact scoped map in the private envelope")
			}
			w.Header().Set("Location", server.URL+"/api/v2/operations/op-1")
			v2WriteOperationFor(w, "op-1", "uid-1", "create", 1, "queued", "none")
		case request.Method == http.MethodGet && request.URL.Path == "/api/v2/operations/op-1":
			if resumed.Load() {
				v2WriteOperationFor(w, "op-1", "uid-1", "create", 1, "succeeded", "complete")
				return
			}
			names := []string{"API_TOKEN", "FOREIGN"}
			if validSubset.Load() {
				names = []string{"OTHER_TOKEN"}
			}
			effect := "none"
			if uncertain.Load() {
				effect = "unknown"
			}
			_ = json.NewEncoder(w).Encode(hostv2.Operation{
				ID: "op-1", ResourceUID: "uid-1", Action: "create", Generation: 1, Status: "waiting_input", Effect: effect,
				CreatedAt: "2026-10-12T00:00:00Z", UpdatedAt: "2026-10-12T00:00:00Z", RetainUntil: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
				InputRequired: &hostv2.InputRequired{Names: names, Reason: "expired"},
			})
		case request.Method == http.MethodPut && request.URL.Path == "/api/v2/operations/op-1/private-inputs":
			continuations.Add(1)
			var input struct {
				PrivateInputs map[string]string `json:"privateInputs"`
			}
			err := json.NewDecoder(request.Body).Decode(&input)
			if !validSubset.Load() || err != nil || !maps.Equal(input.PrivateInputs, values) || request.Header.Get("Idempotency-Key") != "" {
				t.Error("continuation did not supply the whole original map to the accepted Operation")
			}
			v2WriteOperationFor(w, "op-1", "uid-1", "create", 1, "running", "none")
		case request.Method == http.MethodGet && request.URL.Path == "/api/v2/operations/op-2":
			v2WriteOperationFor(w, "op-2", "uid-1", "update", 2, "succeeded", "complete")
		case request.Method == http.MethodPut && request.URL.Path == "/api/v2/resources/uid-1":
			updates.Add(1)
			var update hostv2.UpdateRequest
			err := json.NewDecoder(request.Body).Decode(&update)
			names, _ := v2PrivateInputNames(update.Spec)
			if err != nil || update.PrivateInputs != nil || len(names) != 1 || names[0] != "API_TOKEN" ||
				request.Header.Get("Takoform-Expected-Generation") != "1" || request.Header.Get("Idempotency-Key") == "" {
				t.Error("subset Update did not retain values without a private map")
			}
			w.Header().Set("Location", server.URL+"/api/v2/operations/op-2")
			v2WriteOperationFor(w, "op-2", "uid-1", "update", 2, "succeeded", "complete")
		case request.Method == http.MethodGet && (request.URL.Path == "/api/v2/resources/uid-1" || request.URL.Path == "/api/v2/resources/import-uid"):
			generation, operation := int64(1), "op-1"
			uid, name := "uid-1", "app"
			spec := maps.Clone(configured)
			if request.URL.Path == "/api/v2/resources/import-uid" {
				uid, name = "import-uid", "imported"
			} else if updates.Load() == 1 {
				generation, operation = 2, "op-2"
				spec["requiredSensitiveVars"] = []string{"API_TOKEN"}
			}
			if malformedSpec.Load() {
				spec["healthPath"] = "/%2f"
			}
			output := map[string]any{}
			if malformedOutput.Load() {
				output["unexpected"] = "fixture-only"
			}
			_ = json.NewEncoder(w).Encode(hostv2.Resource{
				UID: uid, Form: form, Space: "prod", Name: name, Generation: generation, LastOperation: operation,
				Phase: "idle", Spec: spec, Observed: map[string]any{}, Output: output,
			})
		default:
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
			http.NotFound(w, request)
		}
	}))
	defer server.Close()
	storePath, root := filepath.Join(t.TempDir(), "intents"), server.URL+"/api/v2"
	if err := intentv2.InitializeBound(storePath, "scope-1", intentv2.StoreBinding{HostAPI: root}); err != nil {
		t.Fatal(err)
	}
	store, err := intentv2.Open(storePath, "scope-1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	data := &v2ProviderData{
		client: hostv2.New(server.URL, "test-token", server.Client()), store: store, endpoint: server.URL,
		hostAPIRoot: root, storeID: "scope-1", space: "prod",
	}
	data.runtimeInputResource, data.runtimeInputFormURL, data.runtimeInputs = "app", form, values
	r, schema := v2TestResource(t, data, form)
	newPlan := func(names ...string) tfsdk.Plan {
		t.Helper()
		want := maps.Clone(configured)
		if len(names) == 0 {
			delete(want, "requiredSensitiveVars")
		} else {
			want["requiredSensitiveVars"] = names
		}
		raw, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		spec := v2StateObject(t, form, v2DecodedSpec(t, form, string(raw)))
		plan := v2TestPlan(t, schema, "app")
		if issues := plan.SetAttribute(ctx, path.Root("spec"), spec); issues.HasError() {
			t.Fatal(issues)
		}
		return plan
	}
	plan := newPlan("API_TOKEN", "OTHER_TOKEN")
	refused := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &refused)
	target := r.target("prod", "app")
	history, err := data.store.Read(ctx, target)
	if !refused.Diagnostics.HasError() || posts.Load() != 0 || err != nil || len(history) != 0 {
		t.Fatal("private-input capability refusal created a mutation or claim")
	}
	allowInputs.Store(true)
	pending := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &pending)
	history, err = data.store.Read(ctx, target)
	if !pending.Diagnostics.HasError() || posts.Load() != 1 || continuations.Load() != 0 ||
		err != nil || len(history) != 1 || history[0].Status != intentv2.StatusAccepted {
		t.Fatalf("mismatched continuation names did not preserve accepted custody: %v", pending.Diagnostics)
	}
	validSubset.Store(true)
	refreshed := resource.ReadResponse{State: pending.State}
	r.Read(ctx, resource.ReadRequest{State: pending.State}, &refreshed)
	if refreshed.Diagnostics.HasError() || len(refreshed.Diagnostics) != 1 || !refreshed.State.Raw.Equal(pending.State.Raw) ||
		continuations.Load() != 0 || posts.Load() != 1 {
		t.Fatal("refresh used the original private map or changed reserved state")
	}
	t.Setenv(privateinputsv2.ContainerEnvironmentVariable, "{deliberately invalid")
	data.runtimeInputResource = ""
	processRefresh := resource.ReadResponse{State: pending.State}
	r.Read(ctx, resource.ReadRequest{State: pending.State}, &processRefresh)
	if processRefresh.Diagnostics.HasError() || !processRefresh.State.Raw.Equal(pending.State.Raw) || continuations.Load() != 0 {
		t.Fatal("refresh parsed the Container process-local source")
	}
	beforePlan := requests.Load()
	planned := v2ContainerProtocolPlan(t, data, storePath, plan, refreshed.State)
	var phase types.String
	planDiags := planned.GetAttribute(ctx, path.Root("phase"), &phase)
	if planDiags.HasError() || !phase.IsUnknown() || requests.Load() != beforePlan {
		t.Fatal("plan failed to offer a computed-only continuation without Host access")
	}
	data.runtimeInputResource = "app"
	if err := os.Unsetenv(privateinputsv2.ContainerEnvironmentVariable); err != nil {
		t.Fatal(err)
	}
	differentPlan := newPlan("API_TOKEN")
	wrongPublic := resource.UpdateResponse{State: refreshed.State}
	r.Update(ctx, resource.UpdateRequest{State: refreshed.State, Plan: differentPlan}, &wrongPublic)
	if !wrongPublic.Diagnostics.HasError() || wrongPublic.Diagnostics[0].Summary() != "Container continuation differs from retained intent" ||
		requests.Load() != beforePlan {
		t.Fatal("explicit Apply reused an Operation with a different public request")
	}
	uncertain.Store(true)
	unknownEffect := resource.UpdateResponse{State: refreshed.State}
	r.Update(ctx, resource.UpdateRequest{State: refreshed.State, Plan: planned}, &unknownEffect)
	if !unknownEffect.Diagnostics.HasError() || continuations.Load() != 0 || posts.Load() != 1 {
		t.Fatal("original data delivered with an unknown Operation effect")
	}
	uncertain.Store(false)
	data.runtimeInputs = nil
	missing := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: plan}, &missing)
	if !missing.Diagnostics.HasError() || missing.State.Raw.IsNull() || continuations.Load() != 0 || posts.Load() != 1 {
		t.Fatal("a Create retry without the original values lost custody or sent a mutation")
	}
	data.runtimeInputs = values
	stillWaiting := resource.UpdateResponse{State: refreshed.State}
	r.Update(ctx, resource.UpdateRequest{State: refreshed.State, Plan: planned}, &stillWaiting)
	if !stillWaiting.Diagnostics.HasError() || stillWaiting.Diagnostics[0].Summary() != "v2 Container private-input continuation refused" ||
		continuations.Load() != 1 || posts.Load() != 1 {
		t.Fatal("repeated waiting_input automatically resent private data")
	}
	resumed.Store(true)
	for _, malformed := range []*atomic.Bool{&malformedSpec, &malformedOutput} {
		malformed.Store(true)
		refused := resource.ReadResponse{State: pending.State}
		r.Read(ctx, resource.ReadRequest{State: pending.State}, &refused)
		history, err = data.store.Read(ctx, target)
		if !refused.Diagnostics.HasError() || !refused.State.Raw.Equal(pending.State.Raw) ||
			err != nil || len(history) != 1 || history[0].Status != intentv2.StatusAccepted {
			t.Fatal("malformed readback durably completed an accepted Operation")
		}
		malformed.Store(false)
	}
	recovered := resource.ReadResponse{State: pending.State}
	r.Read(ctx, resource.ReadRequest{State: pending.State}, &recovered)
	history, err = data.store.Read(ctx, target)
	if recovered.Diagnostics.HasError() || posts.Load() != 1 || continuations.Load() != 1 ||
		err != nil || len(history) != 1 || history[0].Status != intentv2.StatusApplied {
		t.Fatalf("exact accepted Create was not recovered: %v", recovered.Diagnostics)
	}
	completedApply := resource.UpdateResponse{State: refreshed.State}
	r.Update(ctx, resource.UpdateRequest{State: refreshed.State, Plan: planned}, &completedApply)
	if completedApply.Diagnostics.HasError() || !completedApply.State.Raw.Equal(recovered.State.Raw) ||
		updates.Load() != 0 || continuations.Load() != 1 || posts.Load() != 1 {
		t.Fatal("an already completed continuation plan sent an additional mutation")
	}
	data.runtimeInputs = nil
	added := resource.UpdateResponse{State: recovered.State}
	r.Update(ctx, resource.UpdateRequest{State: recovered.State, Plan: newPlan("API_TOKEN", "NEW_TOKEN")}, &added)
	if !added.Diagnostics.HasError() || updates.Load() != 0 {
		t.Fatal("Update with an additional name and no complete map was sent")
	}
	updated := resource.UpdateResponse{State: recovered.State}
	r.Update(ctx, resource.UpdateRequest{State: recovered.State, Plan: newPlan("API_TOKEN")}, &updated)
	history, err = data.store.Read(ctx, target)
	if updated.Diagnostics.HasError() || updates.Load() != 1 || posts.Load() != 1 || continuations.Load() != 1 ||
		err != nil || len(history) != 2 || len(history[1].PrivateInputNames) != 0 {
		t.Fatalf("subset Update did not retain generation and omit the private map: %v", updated.Diagnostics)
	}
	journal, err := json.Marshal(history)
	if err != nil || strings.Contains(string(journal), secret) || strings.Contains(updated.State.Raw.String(), secret) ||
		strings.Contains(recovered.State.Raw.String(), secret) || strings.Contains(plan.Raw.String(), secret) {
		t.Fatal("private input escaped the Host envelope")
	}

	importReply := resource.ImportStateResponse{State: tfsdk.State{Schema: schema.Schema, Raw: v2RawState(t, schema)}}
	r.ImportState(ctx, resource.ImportStateRequest{ID: "import-uid"}, &importReply)
	if importReply.Diagnostics.HasError() {
		t.Fatal(importReply.Diagnostics)
	}
	importedTarget := r.target("prod", "imported")
	for _, malformed := range []*atomic.Bool{&malformedSpec, &malformedOutput} {
		malformed.Store(true)
		refused := resource.ReadResponse{State: importReply.State}
		r.Read(ctx, resource.ReadRequest{State: importReply.State}, &refused)
		_, bound, err := data.store.ReadImportBinding(ctx, importedTarget)
		if !refused.Diagnostics.HasError() || !refused.State.Raw.Equal(importReply.State.Raw) || err != nil || bound {
			t.Fatal("malformed import durably bound the UID")
		}
		malformed.Store(false)
	}
	imported := resource.ReadResponse{State: importReply.State}
	r.Read(ctx, resource.ReadRequest{State: importReply.State}, &imported)
	if binding, bound, err := data.store.ReadImportBinding(ctx, importedTarget); imported.Diagnostics.HasError() ||
		err != nil || !bound || binding.UID != "import-uid" {
		t.Fatal("exact valid Container import did not bind its UID")
	}

	allowInputs.Store(false)
	unknownPlan := newPlan()
	if diags := unknownPlan.SetAttribute(ctx, path.Root("name"), types.StringValue("app-unknown")); diags.HasError() {
		t.Fatal(diags)
	}
	first := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: unknownPlan}, &first)
	history, err = data.store.Read(ctx, r.target("prod", "app-unknown"))
	if !first.Diagnostics.HasError() || first.Diagnostics[0].Summary() != "Unknown v2 Create outcome" || posts.Load() != 2 ||
		err != nil || len(history) != 1 || history[0].Status != intentv2.StatusClaimed || history[0].OperationID != "" {
		t.Fatal("secret-free Create did not durably retain its unknown original request")
	}
	beforeRetry := requests.Load()
	retry := resource.CreateResponse{}
	r.Create(ctx, resource.CreateRequest{Plan: unknownPlan}, &retry)
	if !retry.Diagnostics.HasError() || retry.Diagnostics[0].Summary() != "Unknown pre-ACK v2 outcome" ||
		posts.Load() != 2 || requests.Load() != beforeRetry {
		t.Fatal("lost acknowledgment allowed another Host request")
	}
}

func v2ContainerProtocolPlan(t *testing.T, data *v2ProviderData, storePath string, config tfsdk.Plan, prior tfsdk.State) tfsdk.Plan {
	t.Helper()
	ctx := context.Background()
	candidate := New("5.0.0")()
	var schema frameworkprovider.SchemaResponse
	candidate.Schema(ctx, frameworkprovider.SchemaRequest{}, &schema)
	providerConfig := v2TestProviderConfigRaw(t, schema, map[string]tftypes.Value{
		"endpoint":      tftypes.NewValue(tftypes.String, data.endpoint),
		"host_api_root": tftypes.NewValue(tftypes.String, data.hostAPIRoot),
		"space":         tftypes.NewValue(tftypes.String, data.space),
		"token":         tftypes.NewValue(tftypes.String, "test-token"),
		"store_path":    tftypes.NewValue(tftypes.String, storePath),
		"store_id":      tftypes.NewValue(tftypes.String, data.storeID),
	})
	dynamic := func(value tftypes.Value) *tfprotov6.DynamicValue {
		t.Helper()
		result, err := tfprotov6.NewDynamicValue(value.Type(), value)
		if err != nil {
			t.Fatal(err)
		}
		return &result
	}
	protocol := providerserver.NewProtocol6(candidate)()
	configured, err := protocol.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{Config: dynamic(providerConfig)})
	if err != nil || len(configured.Diagnostics) != 0 {
		t.Fatalf("protocol Configure failed: %v", err)
	}
	result, err := protocol.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: "takoform_container", Config: dynamic(config.Raw), PriorState: dynamic(prior.Raw), ProposedNewState: dynamic(prior.Raw),
	})
	if err != nil || len(result.Diagnostics) != 0 || len(result.RequiresReplace) != 0 {
		t.Fatalf("protocol plan refused exact continuation: %+v, %v", result, err)
	}
	raw, err := result.PlannedState.Unmarshal(prior.Raw.Type())
	if err != nil {
		t.Fatal(err)
	}
	return tfsdk.Plan{Schema: prior.Schema, Raw: raw}
}
