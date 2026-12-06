package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

func TestV1ProtocolSchemaAndReplacement(t *testing.T) {
	ctx := t.Context()
	server := providerserver.NewProtocol6(NewV1("test")())()
	response, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
	if err != nil || len(response.Diagnostics) != 0 || len(response.ResourceSchemas) != len(edgev1.URLs())+1 {
		t.Fatalf("GetProviderSchema: %v, %v", response, err)
	}
	if _, ok := response.ResourceSchemas[v1GenericResourceTypeName]; !ok {
		t.Fatalf("GetProviderSchema missing %q", v1GenericResourceTypeName)
	}
	dynamic := func(value tftypes.Value) *tfprotov6.DynamicValue {
		t.Helper()
		result, err := tfprotov6.NewDynamicValue(value.Type(), value)
		if err != nil {
			t.Fatal(err)
		}
		return &result
	}
	for _, tc := range []struct {
		form         string
		before, next map[string]any
		wantReplace  bool
	}{
		{
			form:        edgev1.WorkerBundleURL,
			before:      map[string]any{"artifact": map[string]any{"url": "https://example.test/one", "sha256": strings.Repeat("a", 64)}},
			next:        map[string]any{"artifact": map[string]any{"url": "https://example.test/two", "sha256": strings.Repeat("a", 64)}},
			wantReplace: true,
		},
		{
			form:   edgev1.AtLeastOnceQueueURL,
			before: map[string]any{"messageRetentionSeconds": 3600},
			next:   map[string]any{"messageRetentionSeconds": 7200},
		},
	} {
		t.Run(tc.form, func(t *testing.T) {
			i := slices.IndexFunc(v1Forms, func(def v1FormDef) bool { return def.form == tc.form })
			if i < 0 {
				t.Fatalf("missing Form %s", tc.form)
			}
			r := &v1Resource{def: v1Forms[i]}
			schema := v1SchemaForTest(t, r)
			prior := v1PlanForTest(t, schema, "resource")
			proposed := prior
			oldSpec, err := v1StateSpec(ctx, r.def, tc.before)
			if err != nil {
				t.Fatal(err)
			}
			newSpec, err := v1StateSpec(ctx, r.def, tc.next)
			if err != nil {
				t.Fatal(err)
			}
			if d := prior.SetAttribute(ctx, path.Root("spec"), oldSpec); d.HasError() {
				t.Fatal(d)
			}
			if d := proposed.SetAttribute(ctx, path.Root("spec"), newSpec); d.HasError() {
				t.Fatal(d)
			}
			config := dynamic(proposed.Raw)
			reference := tftypes.NewValue(tftypes.String, "recovered-client-reference")
			for idx, value := range []*tftypes.Value{&prior.Raw, &proposed.Raw} {
				var fields map[string]tftypes.Value
				if err := value.As(&fields); err != nil {
					t.Fatal(err)
				}
				fields["id"] = tftypes.NewValue(tftypes.String, "uid-1")
				fields["client_reference"] = reference
				if idx == 0 {
					fields["generation"] = tftypes.NewValue(tftypes.Number, 1)
					fields["confirmed_generation"] = tftypes.NewValue(tftypes.Number, 1)
					fields["phase"] = tftypes.NewValue(tftypes.String, "idle")
				}
				*value = tftypes.NewValue(value.Type(), fields)
			}
			result, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
				TypeName: r.def.typeName, PriorState: dynamic(prior.Raw), ProposedNewState: dynamic(proposed.Raw), Config: config,
			})
			if err != nil || len(result.Diagnostics) != 0 {
				t.Fatalf("PlanResourceChange: %v, %v", result, err)
			}
			wantPath := tftypes.NewAttributePath().WithAttributeName("spec").WithAttributeName("artifact")
			if tc.wantReplace {
				if len(result.RequiresReplace) != 1 || !result.RequiresReplace[0].Equal(wantPath) {
					t.Fatalf("replacement paths = %v, want only %v", result.RequiresReplace, wantPath)
				}
			} else if len(result.RequiresReplace) != 0 {
				t.Fatalf("a mutable spec change planned replacement: %v", result.RequiresReplace)
			}
		})
	}
}

func TestV1ProtocolCreateRecoversAfterLostAcknowledgement(t *testing.T) {
	for _, tc := range []string{"transport", "5xx", "wrong operation reference", "wrong resource reference", "wrong resource form", "wrong resource name"} {
		t.Run(tc, func(t *testing.T) {
			testV1ProtocolCreateRecovery(t, tc)
		})
	}
}

func testV1ProtocolCreateRecovery(t *testing.T, scenario string) {
	t.Helper()
	const (
		name = "lost-ack"
		id   = "created-uid"
		time = "2026-12-04T10:00:00Z"
		form = edgev1.ModuleWorkerURL
	)
	var creates, operationLookups int
	var reference, firstKey string
	op := func(status, effect string) string {
		// Real Takoform v1 / Takoserver Operations omit clientReference; only
		// inject a conflicting one to verify explicit mismatch rejection.
		extra := ""
		if scenario == "wrong operation reference" {
			extra = `,"clientReference":"another-reference"`
		}
		return fmt.Sprintf(`{"id":"create-op","resourceUid":%q,"action":"create","generation":1,"status":%q,"reconciling":false,"effect":%q,"createdAt":%q,"updatedAt":%q%s}`,
			id, status, effect, time, time, extra)
	}
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "GET /api/forms":
			return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`, form)), nil
		case "GET /api/operations":
			operationLookups++
			if creates != 2 || reference == "" || req.URL.Query().Get("clientReference") != reference {
				t.Errorf("unexpected Operation recovery before replay or unrelated to Create: creates=%d query=%s", creates, req.URL.RawQuery)
			}
			return v1HTTPResponse(http.StatusOK, `{"items":[`+op("pending", "none")+`],"nextCursor":null}`), nil
		case "POST /api/resources":
			creates++
			var input hostv1.CreateResourceRequest
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil || input.ClientReference == nil {
				t.Errorf("create request missing reference: %v", err)
				return nil, errors.New("missing clientReference")
			}
			key := req.Header.Get("Idempotency-Key")
			if creates == 1 {
				reference = *input.ClientReference
				firstKey = key
				for _, id := range []string{reference, key} {
					if parsed, err := uuid.Parse(id); err != nil || parsed.Version() != 4 || parsed.String() != id {
						t.Errorf("expected a random UUID, got %q", id)
					}
				}
				if key == reference {
					t.Error("create reused the same UUID for the idempotency key and reference")
				}
			} else {
				if key != firstKey || *input.ClientReference != reference {
					t.Errorf("create replay changed identity: key=%q want %q, ref=%q want %q", key, firstKey, *input.ClientReference, reference)
				}
			}
			if scenario != "transport" {
				return v1HTTPResponse(http.StatusBadGateway, ""), nil
			}
			return nil, errors.New("simulated loss of create acknowledgement")
		case "GET /api/operations/create-op":
			return v1HTTPResponse(http.StatusOK, op("succeeded", "complete")), nil
		case "GET /api/resources/" + id:
			resourceForm, resourceName, resourceReference := form, name, reference
			switch scenario {
			case "wrong resource form":
				resourceForm = edgev1.EdgeKVNamespaceURL
			case "wrong resource name":
				resourceName = "other-name"
			case "wrong resource reference":
				resourceReference = "other-reference"
			}
			return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"uid":%q,"form":%q,"name":%q,"clientReference":%q,"generation":1,"confirmed":{"generation":1,"spec":{}},"observedAt":null,"phase":"idle","spec":{},"observed":{},"output":{},"lastOperation":"create-op","lastError":null,"createdAt":%q}`,
				id, resourceForm, resourceName, resourceReference, time)), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})}
	dynamic := func(value tftypes.Value) *tfprotov6.DynamicValue {
		t.Helper()
		result, err := tfprotov6.NewDynamicValue(value.Type(), value)
		if err != nil {
			t.Fatal(err)
		}
		return &result
	}
	ctx := t.Context()
	p := NewV1WithHTTPClient("test", client)()
	server := providerserver.NewProtocol6(p)()
	providerSchema := v1ProviderSchemaForTest(t, p)
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{
		Config: dynamic(v1ProviderRawConfig(t, providerSchema.Schema, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
		})),
	})
	if err != nil || len(configured.Diagnostics) != 0 {
		t.Fatalf("ConfigureProvider: %v, %v", configured, err)
	}

	r := &v1Resource{def: v1Forms[slices.IndexFunc(v1Forms, func(def v1FormDef) bool { return def.form == form })]}
	schema := v1SchemaForTest(t, r)
	config := v1PlanForTest(t, schema, name).Raw
	prior := dynamic(tftypes.NewValue(config.Type(), nil))
	plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName: r.def.typeName, PriorState: prior, ProposedNewState: dynamic(config), Config: dynamic(config),
	})
	if err != nil || len(plan.Diagnostics) != 0 {
		t.Fatalf("PlanResourceChange: %v, %v", plan, err)
	}
	request := &tfprotov6.ApplyResourceChangeRequest{
		TypeName: r.def.typeName, PriorState: prior, PlannedState: plan.PlannedState, Config: dynamic(config),
	}
	result, err := server.ApplyResourceChange(ctx, request)
	if creates != 2 || operationLookups != 1 {
		t.Fatalf("requests after recovery = %d creates, %d operation lookups", creates, operationLookups)
	}
	if strings.HasPrefix(scenario, "wrong ") {
		if err != nil || len(result.Diagnostics) == 0 {
			t.Fatalf("recovery accepted the wrong identity: %v, %v", result, err)
		}
		newState, err := result.NewState.Unmarshal(config.Type())
		if err != nil || !newState.IsNull() {
			t.Fatalf("recovery saved an unverified resource: %v, %v", newState, err)
		}
		return
	}
	if err != nil || len(result.Diagnostics) != 0 {
		t.Fatalf("recover create within its original apply: %v, %v", result, err)
	}
	newState, err := result.NewState.Unmarshal(config.Type())
	if err != nil {
		t.Fatal(err)
	}
	var attributes map[string]tftypes.Value
	if err := newState.As(&attributes); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := attributes["id"].As(&got); err != nil || got != id {
		t.Fatalf("recovered UID = %q, want %q (%v)", got, id, err)
	}
}

func TestV1FencedSpecUpdateAndBilling(t *testing.T) {
	const (
		form = edgev1.AtLeastOnceQueueURL
		now  = "2026-12-04T10:00:00Z"
	)
	allowance := "allowance-1"
	record := hostv1.Resource{
		UID: "queue-uid", Name: "queue", Form: form, Generation: 1, Phase: "idle",
		Spec:     map[string]any{"messageRetentionSeconds": 3600},
		Observed: map[string]any{}, Output: map[string]any{},
		LastOperation: "create-op", CreatedAt: now,
		Billing: &hostv1.ResourceBilling{
			Offering:    hostv1.OfferingRef{ID: "queue-plan", Revision: "rev-1"},
			AllowanceID: &allowance, ExitGraceSeconds: 30,
		},
	}
	op := hostv1.Operation{
		ID: "update-op", ResourceUID: record.UID, Action: "update", Generation: 2,
		Status: "pending", Effect: "none", CreatedAt: now, UpdatedAt: now,
	}
	jsonResponse := func(status int, document any) (*http.Response, error) {
		encoded, err := json.Marshal(document)
		if err != nil {
			return nil, err
		}
		return v1HTTPResponse(status, string(encoded)), nil
	}
	keys := make(map[string]bool)
	var specWrites, polls, billingWrites int
	transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			key := req.Header.Get("Idempotency-Key")
			if key == "" || keys[key] {
				t.Error("each mutation requires a fresh idempotency key")
			}
			keys[key] = true
			if got, expected := req.Header.Get("Expected-Generation"), fmt.Sprint(record.Generation); got != expected {
				t.Errorf("Expected-Generation = %q, want %q", got, expected)
			}
		}
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			body := strings.TrimSuffix(v1TestDiscovery, "}") +
				`,"settlement":{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://host.example/terms","reconcileLimitSeconds":30,"usageDelayLimitSeconds":30,"paymentMethods":[]}}`
			return v1HTTPResponse(http.StatusOK, body), nil
		case "GET /api/offerings/queue-plan/revisions/rev-1":
			return jsonResponse(http.StatusOK, hostv1.Offering{
				ID: "queue-plan", Revision: "rev-1", Form: form, Pricing: "metered",
				Asset: "USD", TaxMode: "exclusive", BillingPrecision: 2,
				Components: []hostv1.TariffComponent{}, AcceptedMethods: []string{},
				ExitGraceSeconds: 30, TermsURL: "https://host.example/terms",
			})
		case "PUT /api/resources/queue-uid":
			specWrites++
			if billingWrites != 1 {
				t.Errorf("spec update ran before combined billing update: billing writes=%d", billingWrites)
			}
			op.Generation = record.Generation + 1
			payload, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(payload), `"force":true`) || !strings.Contains(string(payload), `"messageRetentionSeconds":7200`) {
				t.Errorf("unexpected spec update: %s", payload)
			}
			return jsonResponse(http.StatusAccepted, op)
		case "GET /api/operations/update-op":
			polls++
			op.Status, op.Effect = "succeeded", "complete"
			record.Generation, record.LastOperation = op.Generation, op.ID
			record.Spec = map[string]any{"messageRetentionSeconds": 7200, "deliveryDelaySeconds": 0}
			record.Confirmed = &hostv1.ConfirmedState{Generation: op.Generation, Spec: record.Spec}
			return jsonResponse(http.StatusOK, op)
		case "GET /api/resources/queue-uid":
			return jsonResponse(http.StatusOK, record)
		case "POST /api/resources/queue-uid/billing":
			billingWrites++
			payload, _ := io.ReadAll(req.Body)
			wantAllowance := fmt.Sprintf("allowance-%d", billingWrites+1)
			if string(payload) != fmt.Sprintf(`{"allowanceId":%q}`, wantAllowance) {
				t.Errorf("unexpected billing update: %s", payload)
			}
			record.Generation++
			record.Billing.AllowanceID = &wantAllowance
			return jsonResponse(http.StatusOK, record)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})
	data := v1ConfiguredDataForTest(t, &http.Client{Transport: transport})
	r, schema := v1ResourceForTest(t, data, form)
	ctx := t.Context()
	initial := v1PlanForTest(t, schema, record.Name)
	state := tfsdk.State{Schema: initial.Schema, Raw: initial.Raw}
	var fresh resource.ReadResponse
	if !r.writeCheckedResource(ctx, &state, record, &fresh.Diagnostics) {
		t.Fatal(fresh.Diagnostics)
	}
	newSpec, err := v1StateSpec(ctx, r.def, map[string]any{"messageRetentionSeconds": 7200})
	if err != nil {
		t.Fatal(err)
	}
	plan := tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	if d := plan.SetAttribute(ctx, path.Root("spec"), newSpec); d.HasError() {
		t.Fatal(d)
	}
	for _, update := range []struct {
		newAllowance string
		force        bool
		generation   int64
	}{{"allowance-2", true, 3}, {"allowance-3", false, 4}} {
		if d := plan.SetAttribute(ctx, path.Root("allowance_id"), types.StringValue(update.newAllowance)); d.HasError() {
			t.Fatal(d)
		}
		if d := plan.SetAttribute(ctx, path.Root("force_update"), types.BoolValue(update.force)); d.HasError() {
			t.Fatal(d)
		}
		var response resource.UpdateResponse
		r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &response)
		if response.Diagnostics.HasError() {
			t.Fatal(response.Diagnostics)
		}
		if got := v1ReadGeneration(ctx, response.State, &response.Diagnostics); got != update.generation {
			t.Fatalf("state generation = %d, want %d", got, update.generation)
		}
		if got := v1ReadBilling(ctx, response.State, &response.Diagnostics); got.allowance != update.newAllowance {
			t.Fatalf("state allowance = %q, want %q", got.allowance, update.newAllowance)
		}
		state = response.State
		plan = tfsdk.Plan{Schema: state.Schema, Raw: state.Raw}
	}
	if specWrites != 1 || polls != 1 || billingWrites != 2 {
		t.Fatalf("mutation requests = %d spec updates, %d polls, %d billing updates", specWrites, polls, billingWrites)
	}
}

func TestV1CreateRealWireCrashRecovery(t *testing.T) {
	const now = "2026-12-04T10:00:00Z"

	t.Run("idempotent replay recovers caller reference and privateInputs with exact Idempotency-Key", func(t *testing.T) {
		const (
			form   = edgev1.ContainerURL
			uid    = "container-replayed"
			secret = "super-secret-value"
		)
		var creates int
		var keys []string
		spec := map[string]any{
			"image": "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
			"healthPath": "/health", "workloadRevision": "r1",
			"environment": map[string]any{}, "requiredSensitiveVars": []any{"API_KEY"}, "outboundInternet": false,
		}
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "GET /api/forms":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":true,"interfaces":[]}],"nextCursor":null}`, form)), nil
			case "POST /api/resources":
				creates++
				keys = append(keys, req.Header.Get("Idempotency-Key"))
				var body hostv1.CreateResourceRequest
				if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
					t.Fatalf("decode create body: %v", err)
				}
				if body.ClientReference == nil || *body.ClientReference != "caller-ref-1" {
					t.Errorf("clientReference = %v, want caller-ref-1", body.ClientReference)
				}
				if body.PrivateInputs == nil || (*body.PrivateInputs)["API_KEY"] != secret {
					t.Errorf("privateInputs missing on attempt %d", creates)
				}
				if creates == 1 {
					return nil, errors.New("connection reset after host committed")
				}
				// Real-wire Operation omits clientReference.
				return v1HTTPResponse(http.StatusAccepted, fmt.Sprintf(`{"id":"create-op","resourceUid":%q,"action":"create","generation":1,"status":"pending","reconciling":false,"effect":"none","createdAt":%q,"updatedAt":%q}`, uid, now, now)), nil
			case "GET /api/operations/create-op":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"id":"create-op","resourceUid":%q,"action":"create","generation":1,"status":"succeeded","reconciling":false,"effect":"complete","createdAt":%q,"updatedAt":%q}`, uid, now, now)), nil
			case "GET /api/resources/" + uid:
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, hostv1.Resource{
					UID: uid, Form: form, Name: "my-container", ClientReference: ptrV1String("caller-ref-1"),
					Generation: 1, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: spec},
					Phase: "idle", Spec: spec, Observed: map[string]any{}, Output: map[string]any{},
					LastOperation: "create-op", CreatedAt: now,
				})), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		data := v1ConfiguredDataForTest(t, client)
		data.discovery.PrivateInputs = true
		data.runtimeInputNonce = "AAAAAAAAAAAAAAAAAAAAAA"
		data.runtimeInputs = map[string]string{"API_KEY": secret}
		r, schema := v1ResourceForTest(t, data, form)
		plan := v1PlanWithReferenceForTest(t, schema, "my-container", "caller-ref-1")
		specVal, err := v1StateSpec(t.Context(), r.def, spec)
		if err != nil {
			t.Fatal(err)
		}
		if d := plan.SetAttribute(t.Context(), path.Root("spec"), specVal); d.HasError() {
			t.Fatal(d)
		}
		var resp resource.CreateResponse
		r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("idempotent replay failed: %v", resp.Diagnostics)
		}
		if creates != 2 || len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
			t.Fatalf("replay attempts=%d keys=%v, want 2 with identical Idempotency-Key", creates, keys)
		}
		if got := v1StringValue(t.Context(), resp.State, "id", &resp.Diagnostics).ValueString(); got != uid {
			t.Fatalf("state id = %q, want %q", got, uid)
		}
		if got := v1StringValue(t.Context(), resp.State, "private_input_nonce", &resp.Diagnostics).ValueString(); got != data.runtimeInputNonce {
			t.Fatalf("private_input_nonce = %q, want %q", got, data.runtimeInputNonce)
		}
		if strings.Contains(resp.State.Raw.String(), secret) {
			t.Fatal("secret leaked into state")
		}
	})

	t.Run("slow recovered create preserves verified UID when waitForOperation fails", func(t *testing.T) {
		const (
			form = edgev1.ModuleWorkerURL
			uid  = "slow-recovered-uid"
		)
		var ref string
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "GET /api/forms":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`, form)), nil
			case "POST /api/resources":
				var input hostv1.CreateResourceRequest
				_ = json.NewDecoder(req.Body).Decode(&input)
				if input.ClientReference != nil {
					ref = *input.ClientReference
				}
				return v1HTTPResponse(http.StatusBadGateway, ""), nil
			case "GET /api/operations":
				// Real-wire Operation omits clientReference.
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"id":"slow-op","resourceUid":%q,"action":"create","generation":1,"status":"pending","reconciling":false,"effect":"none","createdAt":%q,"updatedAt":%q}],"nextCursor":null}`, uid, now, now)), nil
			case "GET /api/operations/slow-op":
				// Non-transient error causes waitForOperation to fail with waitErr != nil.
				return v1HTTPResponse(http.StatusInternalServerError, ""), nil
			case "GET /api/resources/" + uid:
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"uid":%q,"form":%q,"name":"slow-worker","clientReference":%q,"generation":1,"confirmed":null,"observedAt":null,"phase":"pending","spec":{},"observed":{},"output":{},"lastOperation":"slow-op","lastError":null,"createdAt":%q}`, uid, form, ref, now)), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		data := v1ConfiguredDataForTest(t, client)
		r, schema := v1ResourceForTest(t, data, form)
		plan := v1PlanForTest(t, schema, "slow-worker")
		var resp resource.CreateResponse
		r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected diagnostic for unconfirmed recovered create")
		}
		var diags = resp.Diagnostics
		if resp.State.Raw.IsNull() {
			t.Fatalf("slow recovered create dropped verified UID; diagnostics=%v", diags)
		}
		if got := v1StringValue(t.Context(), resp.State, "id", &resp.Diagnostics).ValueString(); got != uid {
			t.Fatalf("preserved UID = %q, want %q", got, uid)
		}
	})

	t.Run("direct failed create with effect=none keeps UID on transient 503 GetResource and clears on typed 404", func(t *testing.T) {
		const (
			form = edgev1.ModuleWorkerURL
			uid  = "failed-none-uid"
		)
		for _, tc := range []struct {
			name     string
			status   int
			body     string
			wantKeep bool
		}{
			{name: "transient 503 preserves UID", status: http.StatusServiceUnavailable, body: `{"type":"https://takoform.com/v1/problems/temporarily-unavailable","title":"Unavailable","status":503}`, wantKeep: true},
			{name: "typed 404 clears state", status: http.StatusNotFound, body: `{"type":"https://takoform.com/v1/problems/not-found","title":"Not found","status":404}`, wantKeep: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch req.Method + " " + req.URL.Path {
					case "GET " + hostv1.DiscoveryPath:
						return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
					case "GET /api/forms":
						return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`, form)), nil
					case "POST /api/resources":
						return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"id":"fail-op","resourceUid":%q,"action":"create","generation":1,"status":"failed","reconciling":false,"effect":"none","createdAt":%q,"updatedAt":%q,"error":{"code":"execution_failed","message":"failed before effect"}}`, uid, now, now)), nil
					case "GET /api/resources/" + uid:
						out := v1HTTPResponse(tc.status, tc.body)
						out.Header.Set("Content-Type", "application/problem+json")
						return out, nil
					default:
						t.Fatalf("unexpected request %s %s", req.Method, req.URL)
						return nil, nil
					}
				})}
				data := v1ConfiguredDataForTest(t, client)
				r, schema := v1ResourceForTest(t, data, form)
				plan := v1PlanForTest(t, schema, "fail-worker")
				var resp resource.CreateResponse
				r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &resp)
				if !resp.Diagnostics.HasError() {
					t.Fatal("failed create returned no diagnostic")
				}
				kept := !resp.State.Raw.IsNull()
				if kept != tc.wantKeep {
					t.Fatalf("state kept=%t, want %t; diagnostics=%v", kept, tc.wantKeep, resp.Diagnostics)
				}
				if tc.wantKeep {
					if got := v1StringValue(t.Context(), resp.State, "id", &resp.Diagnostics).ValueString(); got != uid {
						t.Fatalf("kept UID = %q, want %q", got, uid)
					}
				}
			})
		}
	})
}
