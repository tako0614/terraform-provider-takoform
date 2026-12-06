package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

const (
	testPostgresFormURL = "https://db.forms.example/forms/PostgresDatabase/1.0.0/"
	testRedisFormURL    = "https://cache.forms.example/forms/RedisCluster/1.0.0/"
	testImmutableForm   = "https://immutable.forms.example/forms/SignedSnapshot/1.0.0/"
)

// fakeV1Host is a thread-safe in-memory Takoform v1 Host used for protocol v6
// and real OpenTofu CLI tests of takoform_resource and multi-host composition.
type fakeV1Host struct {
	mu sync.Mutex

	baseURL       string
	expectedToken string
	privateInputs bool
	settlement    bool

	forms     map[string]hostv1.FormSupport
	offerings []hostv1.Offering

	resources       map[string]*hostv1.Resource
	operations      map[string]*hostv1.Operation
	privateStored   map[string]map[string]string
	idempotencySeen map[string]hostv1.Operation
	billingKeys     map[string]bool

	nextUID   int
	nextOpID  int
	createOps int
	updateOps int
	noopOps   int
	billingOp int
	deleteOps int

	lastCreateReq  *hostv1.CreateResourceRequest
	lastUpdateReq  *hostv1.UpdateResourceRequest
	lastUpdateGen  string
	lastUpdateKey  string
	lastDeleteGen  string
	lastDeleteKey  string
	outputBuilder  func(form, uid, name string, spec map[string]any) map[string]any
	forceNoOpOnPut bool
}

func newFakeV1Host(baseURL, token string, privateInputs, settlement bool) *fakeV1Host {
	return &fakeV1Host{
		baseURL:         baseURL,
		expectedToken:   token,
		privateInputs:   privateInputs,
		settlement:      settlement,
		forms:           make(map[string]hostv1.FormSupport),
		resources:       make(map[string]*hostv1.Resource),
		operations:      make(map[string]*hostv1.Operation),
		privateStored:   make(map[string]map[string]string),
		idempotencySeen: make(map[string]hostv1.Operation),
		billingKeys:     make(map[string]bool),
	}
}

func (h *fakeV1Host) addForm(formURL string, update, privateInputs bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.forms[formURL] = hostv1.FormSupport{
		Form:          formURL,
		Update:        update,
		PrivateInputs: privateInputs,
		Interfaces:    []string{},
	}
}

func (h *fakeV1Host) addOffering(offering hostv1.Offering) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.offerings = append(h.offerings, offering)
}

func (h *fakeV1Host) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	encoded, err := jsonv2.Marshal(payload)
	if err != nil {
		panic(err)
	}
	_, _ = w.Write(encoded)
}

func (h *fakeV1Host) writeProblem(w http.ResponseWriter, status int, problemType hostv1.ProblemType, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   string(problemType),
		"title":  title,
		"detail": detail,
		"status": status,
	})
}

func (h *fakeV1Host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	const now = "2026-12-06T12:00:00Z"

	if r.Method == http.MethodGet && r.URL.Path == hostv1.DiscoveryPath {
		doc := map[string]any{
			"api":            hostv1.APIVersion,
			"baseUrl":        h.baseURL,
			"authentication": map[string]any{"schemes": []string{"Bearer"}},
			"publicForms":    true,
			"login":          false,
			"privateInputs":  h.privateInputs,
			"extensions":     map[string]any{},
			"limits": map[string]any{
				"maxRequestBytes":         1048576,
				"maxPageSize":             100,
				"replayWindowSeconds":     300,
				"operationTimeoutSeconds": 30,
			},
		}
		if h.settlement {
			doc["settlement"] = map[string]any{
				"publicOfferings":        true,
				"taxMode":                "exclusive",
				"termsUrl":               "https://terms.example/takoform",
				"reconcileLimitSeconds":  60,
				"usageDelayLimitSeconds": 60,
				"paymentMethods":         []any{},
			}
		}
		h.writeJSON(w, http.StatusOK, doc)
		return
	}

	if r.Method == http.MethodGet && r.URL.Path == "/api/forms" {
		h.mu.Lock()
		defer h.mu.Unlock()
		filter := r.URL.Query().Get("form")
		items := []hostv1.FormSupport{}
		if filter != "" {
			if support, ok := h.forms[filter]; ok {
				items = append(items, support)
			}
		} else {
			for _, support := range h.forms {
				items = append(items, support)
			}
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"items": items, "nextCursor": nil})
		return
	}

	if r.Method == http.MethodGet && r.URL.Path == "/api/offerings" {
		h.mu.Lock()
		defer h.mu.Unlock()
		filter := r.URL.Query().Get("form")
		items := []hostv1.Offering{}
		for _, off := range h.offerings {
			if filter == "" || off.Form == filter {
				items = append(items, off)
			}
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"items": items, "nextCursor": nil})
		return
	}

	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/offerings/") {
		rest := strings.TrimPrefix(r.URL.Path, "/api/offerings/")
		parts := strings.Split(rest, "/revisions/")
		if len(parts) == 2 {
			h.mu.Lock()
			defer h.mu.Unlock()
			for _, off := range h.offerings {
				if off.ID == parts[0] && off.Revision == parts[1] {
					h.writeJSON(w, http.StatusOK, off)
					return
				}
			}
		}
		h.writeProblem(w, http.StatusNotFound, hostv1.ProblemNotFound, "Not found", "offering not found")
		return
	}

	if h.expectedToken != "" && r.Header.Get("Authorization") != "Bearer "+h.expectedToken {
		h.writeProblem(w, http.StatusUnauthorized, hostv1.ProblemUnauthenticated, "Unauthorized", "missing or invalid bearer token")
		return
	}

	// POST /api/resources
	if r.Method == http.MethodPost && r.URL.Path == "/api/resources" {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			h.writeProblem(w, http.StatusBadRequest, hostv1.ProblemInvalidRequest, "Bad request", err.Error())
			return
		}
		var req hostv1.CreateResourceRequest
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if err := dec.Decode(&req); err != nil {
			h.writeProblem(w, http.StatusBadRequest, hostv1.ProblemInvalidRequest, "Invalid JSON", err.Error())
			return
		}
		key := r.Header.Get("Idempotency-Key")
		h.mu.Lock()
		defer h.mu.Unlock()
		if prev, ok := h.idempotencySeen[key]; ok {
			status := http.StatusOK
			if prev.Status == "pending" {
				status = http.StatusAccepted
			}
			h.writeJSON(w, status, prev)
			return
		}
		if _, supported := h.forms[req.Form]; !supported {
			h.writeProblem(w, http.StatusUnprocessableEntity, hostv1.ProblemInvalidSpec, "Unsupported form", req.Form)
			return
		}
		for _, existing := range h.resources {
			if existing.Form == req.Form && existing.Name == req.Name {
				h.writeProblem(w, http.StatusConflict, hostv1.ProblemNameConflict, "Name conflict", "already exists")
				return
			}
		}
		h.nextUID++
		h.nextOpID++
		h.createOps++
		uid := fmt.Sprintf("res-%d", h.nextUID)
		opID := fmt.Sprintf("op-%d", h.nextOpID)
		reqCopy := req
		h.lastCreateReq = &reqCopy

		output := map[string]any{"resourceName": req.Name}
		if h.outputBuilder != nil {
			output = h.outputBuilder(req.Form, uid, req.Name, req.Spec)
		}
		var billing *hostv1.ResourceBilling
		if req.Settlement != nil {
			billing = &hostv1.ResourceBilling{
				Offering:         req.Settlement.Offering,
				AllowanceID:      req.Settlement.AllowanceID,
				ExitGraceSeconds: 30,
			}
		}
		rec := &hostv1.Resource{
			UID:             uid,
			Form:            req.Form,
			Name:            req.Name,
			ClientReference: req.ClientReference,
			Generation:      1,
			Confirmed:       &hostv1.ConfirmedState{Generation: 1, Spec: req.Spec},
			Phase:           "idle",
			Spec:            req.Spec,
			Observed:        map[string]any{"ready": true, "generation": json.Number("1")},
			Output:          output,
			LastOperation:   opID,
			CreatedAt:       now,
			Billing:         billing,
		}
		h.resources[uid] = rec
		if req.PrivateInputs != nil {
			h.privateStored[uid] = cloneV3RuntimeInputStrings(*req.PrivateInputs)
		}
		op := hostv1.Operation{
			ID:              opID,
			ResourceUID:     uid,
			ClientReference: req.ClientReference,
			Action:          "create",
			Generation:      1,
			Status:          "pending",
			Reconciling:     false,
			Effect:          "none",
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		opCopy := op
		h.operations[opID] = &opCopy
		h.idempotencySeen[key] = op
		h.writeJSON(w, http.StatusAccepted, op)
		return
	}

	// GET /api/operations
	if r.Method == http.MethodGet && r.URL.Path == "/api/operations" {
		h.mu.Lock()
		defer h.mu.Unlock()
		refFilter := r.URL.Query().Get("clientReference")
		items := []hostv1.Operation{}
		for _, op := range h.operations {
			if refFilter == "" || (op.ClientReference != nil && *op.ClientReference == refFilter) {
				items = append(items, *op)
			}
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"items": items, "nextCursor": nil})
		return
	}

	// GET /api/operations/{id}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/operations/") {
		opID := strings.TrimPrefix(r.URL.Path, "/api/operations/")
		h.mu.Lock()
		defer h.mu.Unlock()
		op, ok := h.operations[opID]
		if !ok {
			h.writeProblem(w, http.StatusNotFound, hostv1.ProblemNotFound, "Not found", "operation not found")
			return
		}
		if op.Status == "pending" {
			op.Status = "succeeded"
			op.Effect = "complete"
			op.Reconciling = false
		}
		h.writeJSON(w, http.StatusOK, *op)
		return
	}

	// POST /api/resources/{uid}/billing
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/resources/") && strings.HasSuffix(r.URL.Path, "/billing") {
		uid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/resources/"), "/billing")
		var req hostv1.UpdateResourceBillingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.writeProblem(w, http.StatusBadRequest, hostv1.ProblemInvalidRequest, "Invalid JSON", err.Error())
			return
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		rec, ok := h.resources[uid]
		if !ok {
			h.writeProblem(w, http.StatusNotFound, hostv1.ProblemNotFound, "Not found", "resource not found")
			return
		}
		if r.Header.Get("Expected-Generation") != fmt.Sprintf("%d", rec.Generation) {
			h.writeProblem(w, http.StatusPreconditionFailed, hostv1.ProblemGenerationMismatch, "Generation mismatch", "stale generation")
			return
		}
		key := r.Header.Get("Idempotency-Key")
		if key == "" || h.billingKeys[key] {
			h.writeProblem(w, http.StatusConflict, hostv1.ProblemIdempotencyConflict, "Idempotency conflict", "reused key")
			return
		}
		h.billingKeys[key] = true
		h.billingOp++
		rec.Generation++
		if rec.Confirmed != nil {
			rec.Confirmed.Generation = rec.Generation
		}
		if rec.Billing == nil {
			rec.Billing = &hostv1.ResourceBilling{ExitGraceSeconds: 30}
		}
		if req.Offering != nil {
			rec.Billing.Offering = *req.Offering
		}
		rec.Billing.AllowanceID = req.AllowanceID
		h.writeJSON(w, http.StatusOK, *rec)
		return
	}

	// /api/resources/{uid}
	if strings.HasPrefix(r.URL.Path, "/api/resources/") {
		uid := strings.TrimPrefix(r.URL.Path, "/api/resources/")
		h.mu.Lock()
		defer h.mu.Unlock()
		rec, ok := h.resources[uid]
		if !ok {
			h.writeProblem(w, http.StatusNotFound, hostv1.ProblemNotFound, "Not found", "resource not found")
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.writeJSON(w, http.StatusOK, *rec)
			return
		case http.MethodPut:
			if r.Header.Get("Expected-Generation") != fmt.Sprintf("%d", rec.Generation) {
				h.writeProblem(w, http.StatusPreconditionFailed, hostv1.ProblemGenerationMismatch, "Generation mismatch", "stale generation")
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				h.writeProblem(w, http.StatusBadRequest, hostv1.ProblemInvalidRequest, "Bad request", err.Error())
				return
			}
			var req hostv1.UpdateResourceRequest
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.UseNumber()
			if err := dec.Decode(&req); err != nil {
				h.writeProblem(w, http.StatusBadRequest, hostv1.ProblemInvalidRequest, "Invalid JSON", err.Error())
				return
			}
			reqCopy := req
			h.lastUpdateReq = &reqCopy
			h.lastUpdateGen = r.Header.Get("Expected-Generation")
			h.lastUpdateKey = r.Header.Get("Idempotency-Key")
			force := req.Force != nil && *req.Force
			if h.forceNoOpOnPut || (!force && req.PrivateInputs == nil && equalV2JSON(rec.Spec, req.Spec)) {
				h.noopOps++
				w.WriteHeader(http.StatusNoContent)
				return
			}
			h.updateOps++
			h.nextOpID++
			opID := fmt.Sprintf("op-%d", h.nextOpID)
			rec.Generation++
			rec.Spec = req.Spec
			rec.Confirmed = &hostv1.ConfirmedState{Generation: rec.Generation, Spec: req.Spec}
			rec.Observed = map[string]any{"ready": true, "generation": json.Number(fmt.Sprintf("%d", rec.Generation))}
			if h.outputBuilder != nil {
				rec.Output = h.outputBuilder(rec.Form, rec.UID, rec.Name, rec.Spec)
			}
			rec.LastOperation = opID
			if req.PrivateInputs != nil {
				h.privateStored[uid] = cloneV3RuntimeInputStrings(*req.PrivateInputs)
			}
			op := hostv1.Operation{
				ID:          opID,
				ResourceUID: uid,
				Action:      "update",
				Generation:  rec.Generation,
				Status:      "pending",
				Reconciling: false,
				Effect:      "none",
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			opCopy := op
			h.operations[opID] = &opCopy
			h.writeJSON(w, http.StatusAccepted, op)
			return
		case http.MethodDelete:
			if r.Header.Get("Expected-Generation") != fmt.Sprintf("%d", rec.Generation) {
				h.writeProblem(w, http.StatusPreconditionFailed, hostv1.ProblemGenerationMismatch, "Generation mismatch", "stale generation")
				return
			}
			h.deleteOps++
			h.nextOpID++
			opID := fmt.Sprintf("op-%d", h.nextOpID)
			h.lastDeleteGen = r.Header.Get("Expected-Generation")
			h.lastDeleteKey = r.Header.Get("Idempotency-Key")
			op := hostv1.Operation{
				ID:          opID,
				ResourceUID: uid,
				Action:      "delete",
				Generation:  rec.Generation + 1,
				Status:      "pending",
				Reconciling: false,
				Effect:      "none",
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			opCopy := op
			h.operations[opID] = &opCopy
			delete(h.resources, uid)
			delete(h.privateStored, uid)
			h.writeJSON(w, http.StatusAccepted, op)
			return
		}
	}

	h.writeProblem(w, http.StatusNotFound, hostv1.ProblemNotFound, "Not found", r.URL.Path)
}

func v1GenericRawConfig(t *testing.T, schemaResp resource.SchemaResponse, values map[string]tftypes.Value) tftypes.Value {
	t.Helper()
	if values == nil {
		values = map[string]tftypes.Value{}
	}
	return v1RawResource(t, schemaResp, values)
}

func v1AttrString(t *testing.T, val tftypes.Value, name string) (string, bool) {
	t.Helper()
	var attrs map[string]tftypes.Value
	if err := val.As(&attrs); err != nil {
		t.Fatalf("decode state attrs: %v", err)
	}
	attr, ok := attrs[name]
	if !ok || attr.IsNull() || !attr.IsKnown() {
		return "", false
	}
	var out string
	if err := attr.As(&out); err != nil {
		t.Fatalf("decode string attr %q: %v", name, err)
	}
	return out, true
}

func testV1Offering(id, revision, formURL, pricing string) hostv1.Offering {
	return hostv1.Offering{
		ID:               id,
		Revision:         revision,
		Form:             formURL,
		Pricing:          pricing,
		Asset:            "USD",
		TaxMode:          "exclusive",
		BillingPrecision: 2,
		Components:       []hostv1.TariffComponent{},
		ExitGraceSeconds: 30,
		AcceptedMethods:  []string{},
		TermsURL:         "https://terms.example/takoform",
	}
}

func TestV1GenericResourceFullLifecycleProtocolV6(t *testing.T) {
	ctx := t.Context()
	host := newFakeV1Host("https://host.example/api", "secret-host-token", true, true)
	host.addForm(testPostgresFormURL, true, true)
	host.addOffering(testV1Offering("pg-standard", "rev-1", testPostgresFormURL, "metered"))
	host.addOffering(testV1Offering("pg-ha", "rev-2", testPostgresFormURL, "metered"))
	host.outputBuilder = func(form, uid, name string, spec map[string]any) map[string]any {
		return map[string]any{
			"host":          name + ".db.internal",
			"connectionUrl": fmt.Sprintf("postgres://%s.db.internal:5432/app", name),
			"storageGb":     spec["storageGb"],
		}
	}

	httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		host.ServeHTTP(rec, req)
		return rec.Result(), nil
	})}

	const (
		nonce1  = "AAAAAAAAAAAAAAAAAAAAAA"
		nonce2  = "AgICAgICAgICAgICAgICAg"
		secret1 = "pg-admin-secret-value-1"
		secret2 = "pg-admin-secret-value-2"
	)

	configureServer := func(nonce, secretVal string) tfprotov6.ProviderServer {
		return v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint":                tftypes.NewValue(tftypes.String, "https://host.example"),
			"token":                   tftypes.NewValue(tftypes.String, "secret-host-token"),
			"settlement_allowance_id": tftypes.NewValue(tftypes.String, "alw_primary"),
			"runtime_input_nonce":     tftypes.NewValue(tftypes.String, nonce),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{"ADMIN_PASSWORD": tftypes.NewValue(tftypes.String, secretVal)},
			),
		})
	}

	server := configureServer(nonce1, secret1)
	schemaResp := v1SchemaForTest(t, newV1GenericResource())
	objType := schemaResp.Schema.Type().TerraformType(ctx)
	nullState := tftypes.NewValue(objType, nil)

	// 1. Create with pretty-printed, differently-ordered spec_json + offering + private_input_nonce.
	prettySpec := "{\n  \"storageGb\": 20.0,\n  \"engine\": \"postgres\"\n}"
	cfg1 := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
		"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
		"name":                tftypes.NewValue(tftypes.String, "orders-db"),
		"spec_json":           tftypes.NewValue(tftypes.String, prettySpec),
		"offering_id":         tftypes.NewValue(tftypes.String, "pg-standard"),
		"private_input_nonce": tftypes.NewValue(tftypes.String, nonce1),
	})
	plan1, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         v1GenericResourceTypeName,
		PriorState:       v1DynamicValueForTest(t, nullState),
		ProposedNewState: v1DynamicValueForTest(t, cfg1),
		Config:           v1DynamicValueForTest(t, cfg1),
	})
	if err != nil || len(plan1.Diagnostics) != 0 {
		t.Fatalf("Create plan failed: err=%v diags=%v", err, plan1.Diagnostics)
	}
	apply1, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:     v1GenericResourceTypeName,
		PriorState:   v1DynamicValueForTest(t, nullState),
		PlannedState: plan1.PlannedState,
		Config:       v1DynamicValueForTest(t, cfg1),
	})
	if err != nil || len(apply1.Diagnostics) != 0 {
		t.Fatalf("Create apply failed: err=%v diags=%v", err, apply1.Diagnostics)
	}
	state1, err := apply1.NewState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(state1.String(), secret1) {
		t.Fatal("private input leaked into Terraform state on Create")
	}
	uid, ok := v1AttrString(t, state1, "id")
	if !ok || uid == "" {
		t.Fatalf("missing resource UID in state: %v", state1)
	}
	if gotSpec, _ := v1AttrString(t, state1, "spec_json"); gotSpec != prettySpec {
		t.Fatalf("Create did not preserve caller spec_json formatting: got %q want %q", gotSpec, prettySpec)
	}
	if gotAllowance, _ := v1AttrString(t, state1, "allowance_id"); gotAllowance != "alw_primary" {
		t.Fatalf("allowance_id = %q, want alw_primary", gotAllowance)
	}
	if gotNonce, _ := v1AttrString(t, state1, "private_input_nonce"); gotNonce != nonce1 {
		t.Fatalf("private_input_nonce = %q, want %q", gotNonce, nonce1)
	}
	if host.lastCreateReq == nil || host.lastCreateReq.PrivateInputs == nil || (*host.lastCreateReq.PrivateInputs)["ADMIN_PASSWORD"] != secret1 {
		t.Fatalf("Host did not receive expected privateInputs on Create: %+v", host.lastCreateReq)
	}

	// 2. Read (?refresh=true) must preserve caller spec_json formatting.
	readResp, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
		TypeName:     v1GenericResourceTypeName,
		CurrentState: v1DynamicValueForTest(t, state1),
	})
	if err != nil || len(readResp.Diagnostics) != 0 {
		t.Fatalf("Read failed: err=%v diags=%v", err, readResp.Diagnostics)
	}
	readState, err := readResp.NewState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}
	if gotSpec, _ := v1AttrString(t, readState, "spec_json"); gotSpec != prettySpec {
		t.Fatalf("Read lost caller spec_json formatting: got %q want %q", gotSpec, prettySpec)
	}

	// 3. Zero-drift Plan when HCL reformats spec_json (different key order, whitespace, and 20 vs 20.0).
	reformattedSpec := `{"engine":"postgres","storageGb":20}`
	cfgReformatted := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
		"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
		"name":                tftypes.NewValue(tftypes.String, "orders-db"),
		"spec_json":           tftypes.NewValue(tftypes.String, reformattedSpec),
		"offering_id":         tftypes.NewValue(tftypes.String, "pg-standard"),
		"private_input_nonce": tftypes.NewValue(tftypes.String, nonce1),
	})
	// Simulate Terraform proposed state inheriting computed values from state1.
	proposedNoop := v1ProposedUpdateForTest(t, readState, cfgReformatted)
	planNoop, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         v1GenericResourceTypeName,
		PriorState:       v1DynamicValueForTest(t, readState),
		ProposedNewState: v1DynamicValueForTest(t, proposedNoop),
		Config:           v1DynamicValueForTest(t, cfgReformatted),
	})
	if err != nil || len(planNoop.Diagnostics) != 0 {
		t.Fatalf("Zero-drift plan failed: err=%v diags=%v", err, planNoop.Diagnostics)
	}
	if len(planNoop.RequiresReplace) != 0 {
		t.Fatalf("Zero-drift plan unexpectedly requested replace: %v", planNoop.RequiresReplace)
	}
	plannedNoopVal, err := planNoop.PlannedState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}
	if !plannedNoopVal.Equal(readState) {
		t.Fatalf("semantically equal spec_json produced plan drift:\nprior:   %v\nplanned: %v", readState, plannedNoopVal)
	}

	// 4. In-place Update: spec_json + offering_id + allowance_id + private_input_nonce rotation.
	server2 := configureServer(nonce2, secret2)
	specUpdated := `{"engine":"postgres","storageGb":40}`
	cfg2 := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
		"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
		"name":                tftypes.NewValue(tftypes.String, "orders-db"),
		"spec_json":           tftypes.NewValue(tftypes.String, specUpdated),
		"offering_id":         tftypes.NewValue(tftypes.String, "pg-ha"),
		"allowance_id":        tftypes.NewValue(tftypes.String, "alw_prod"),
		"private_input_nonce": tftypes.NewValue(tftypes.String, nonce2),
	})
	proposed2 := v1ProposedUpdateForTest(t, readState, cfg2)
	plan2, err := server2.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         v1GenericResourceTypeName,
		PriorState:       v1DynamicValueForTest(t, readState),
		ProposedNewState: v1DynamicValueForTest(t, proposed2),
		Config:           v1DynamicValueForTest(t, cfg2),
	})
	if err != nil || len(plan2.Diagnostics) != 0 || len(plan2.RequiresReplace) != 0 {
		t.Fatalf("Update plan failed: err=%v diags=%v replace=%v", err, plan2.Diagnostics, plan2.RequiresReplace)
	}
	apply2, err := server2.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:     v1GenericResourceTypeName,
		PriorState:   v1DynamicValueForTest(t, readState),
		PlannedState: plan2.PlannedState,
		Config:       v1DynamicValueForTest(t, cfg2),
	})
	if err != nil || len(apply2.Diagnostics) != 0 {
		t.Fatalf("Update apply failed: err=%v diags=%v", err, apply2.Diagnostics)
	}
	state2, err := apply2.NewState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(state2.String(), secret2) {
		t.Fatal("rotated private input leaked into Terraform state on Update")
	}
	if host.billingOp != 1 || host.updateOps != 1 {
		t.Fatalf("expected 1 billing op and 1 spec update, got billing=%d update=%d", host.billingOp, host.updateOps)
	}
	if host.lastUpdateGen != "2" || host.lastUpdateKey == "" {
		t.Fatalf("PUT did not use bumped generation after billing update: gen=%q key=%q", host.lastUpdateGen, host.lastUpdateKey)
	}
	if host.lastUpdateReq == nil || host.lastUpdateReq.PrivateInputs == nil || (*host.lastUpdateReq.PrivateInputs)["ADMIN_PASSWORD"] != secret2 {
		t.Fatalf("PUT did not deliver rotated privateInputs: %+v", host.lastUpdateReq)
	}
	if gotOffering, _ := v1AttrString(t, state2, "offering_id"); gotOffering != "pg-ha" {
		t.Fatalf("offering_id = %q, want pg-ha", gotOffering)
	}
	if gotAllowance, _ := v1AttrString(t, state2, "allowance_id"); gotAllowance != "alw_prod" {
		t.Fatalf("allowance_id = %q, want alw_prod", gotAllowance)
	}
	if gotNonce, _ := v1AttrString(t, state2, "private_input_nonce"); gotNonce != nonce2 {
		t.Fatalf("private_input_nonce = %q, want %q", gotNonce, nonce2)
	}

	// 5. Unrelated spec_json update without rotating nonce omits privateInputs.
	spec3 := `{"engine":"postgres","storageGb":60}`
	cfg3 := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
		"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
		"name":                tftypes.NewValue(tftypes.String, "orders-db"),
		"spec_json":           tftypes.NewValue(tftypes.String, spec3),
		"offering_id":         tftypes.NewValue(tftypes.String, "pg-ha"),
		"allowance_id":        tftypes.NewValue(tftypes.String, "alw_prod"),
		"private_input_nonce": tftypes.NewValue(tftypes.String, nonce2),
	})
	proposed3 := v1ProposedUpdateForTest(t, state2, cfg3)
	plan3, err := server2.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         v1GenericResourceTypeName,
		PriorState:       v1DynamicValueForTest(t, state2),
		ProposedNewState: v1DynamicValueForTest(t, proposed3),
		Config:           v1DynamicValueForTest(t, cfg3),
	})
	if err != nil || len(plan3.Diagnostics) != 0 {
		t.Fatalf("Unrelated update plan failed: err=%v diags=%v", err, plan3.Diagnostics)
	}
	apply3, err := server2.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:     v1GenericResourceTypeName,
		PriorState:   v1DynamicValueForTest(t, state2),
		PlannedState: plan3.PlannedState,
		Config:       v1DynamicValueForTest(t, cfg3),
	})
	if err != nil || len(apply3.Diagnostics) != 0 {
		t.Fatalf("Unrelated update apply failed: err=%v diags=%v", err, apply3.Diagnostics)
	}
	if host.lastUpdateReq.PrivateInputs != nil {
		t.Fatalf("unrelated spec update unexpectedly re-sent privateInputs: %+v", host.lastUpdateReq.PrivateInputs)
	}
	state3, err := apply3.NewState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}

	// 6. Explicit no-op Update hits 204 No Content and keeps generation unchanged (4).
	applyNoop, err := server2.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:     v1GenericResourceTypeName,
		PriorState:   v1DynamicValueForTest(t, state3),
		PlannedState: v1DynamicValueForTest(t, state3),
		Config:       v1DynamicValueForTest(t, cfg3),
	})
	if err != nil || len(applyNoop.Diagnostics) != 0 {
		t.Fatalf("204 no-op update failed: err=%v diags=%v", err, applyNoop.Diagnostics)
	}
	if host.noopOps != 1 {
		t.Fatalf("expected 1 HTTP 204 no-op update, got %d", host.noopOps)
	}
	stateAfterNoop, err := applyNoop.NewState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}
	if !stateAfterNoop.Equal(state3) {
		t.Fatalf("204 no-op altered state:\nbefore: %v\nafter:  %v", state3, stateAfterNoop)
	}

	// 7. Import by pure UID adopts form, name, spec_json, billing, and produces zero drift.
	impResp, err := server2.ImportResourceState(ctx, &tfprotov6.ImportResourceStateRequest{
		TypeName: v1GenericResourceTypeName,
		ID:       uid,
	})
	if err != nil || len(impResp.Diagnostics) != 0 || len(impResp.ImportedResources) != 1 {
		t.Fatalf("ImportResourceState failed: err=%v diags=%v count=%d", err, impResp.Diagnostics, len(impResp.ImportedResources))
	}
	impRead, err := server2.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
		TypeName:     v1GenericResourceTypeName,
		CurrentState: impResp.ImportedResources[0].State,
	})
	if err != nil || len(impRead.Diagnostics) != 0 {
		t.Fatalf("Read after Import failed: err=%v diags=%v", err, impRead.Diagnostics)
	}
	importedState, err := impRead.NewState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}
	if gotForm, _ := v1AttrString(t, importedState, "form"); gotForm != testPostgresFormURL {
		t.Fatalf("imported form = %q, want %q", gotForm, testPostgresFormURL)
	}
	if gotName, _ := v1AttrString(t, importedState, "name"); gotName != "orders-db" {
		t.Fatalf("imported name = %q, want orders-db", gotName)
	}
	if _, hasNonce := v1AttrString(t, importedState, "private_input_nonce"); hasNonce {
		t.Fatal("imported resource unexpectedly populated private_input_nonce")
	}

	// Plan after Import with differently formatted JSON must produce ZERO drift.
	cfgAfterImport := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
		"form":         tftypes.NewValue(tftypes.String, testPostgresFormURL),
		"name":         tftypes.NewValue(tftypes.String, "orders-db"),
		"spec_json":    tftypes.NewValue(tftypes.String, "{\n  \"storageGb\": 60,\n  \"engine\": \"postgres\"\n}"),
		"offering_id":  tftypes.NewValue(tftypes.String, "pg-ha"),
		"allowance_id": tftypes.NewValue(tftypes.String, "alw_prod"),
	})
	proposedAfterImport := v1ProposedUpdateForTest(t, importedState, cfgAfterImport)
	planAfterImport, err := server2.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
		TypeName:         v1GenericResourceTypeName,
		PriorState:       v1DynamicValueForTest(t, importedState),
		ProposedNewState: v1DynamicValueForTest(t, proposedAfterImport),
		Config:           v1DynamicValueForTest(t, cfgAfterImport),
	})
	if err != nil || len(planAfterImport.Diagnostics) != 0 || len(planAfterImport.RequiresReplace) != 0 {
		t.Fatalf("Plan after import failed: err=%v diags=%v replace=%v", err, planAfterImport.Diagnostics, planAfterImport.RequiresReplace)
	}
	plannedAfterImportVal, err := planAfterImport.PlannedState.Unmarshal(objType)
	if err != nil {
		t.Fatal(err)
	}
	if !plannedAfterImportVal.Equal(importedState) {
		t.Fatalf("Plan after import had drift:\nimported: %v\nplanned:  %v", importedState, plannedAfterImportVal)
	}

	// 8. Delete with Expected-Generation + Idempotency-Key.
	delResp, err := server2.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
		TypeName:     v1GenericResourceTypeName,
		PriorState:   v1DynamicValueForTest(t, stateAfterNoop),
		PlannedState: v1DynamicValueForTest(t, nullState),
		Config:       v1DynamicValueForTest(t, nullState),
	})
	if err != nil || len(delResp.Diagnostics) != 0 {
		t.Fatalf("Delete failed: err=%v diags=%v", err, delResp.Diagnostics)
	}
	if host.deleteOps != 1 || host.lastDeleteGen != "4" || host.lastDeleteKey == "" {
		t.Fatalf("Delete protocol mismatch: ops=%d gen=%q key=%q", host.deleteOps, host.lastDeleteGen, host.lastDeleteKey)
	}
	delState, err := delResp.NewState.Unmarshal(objType)
	if err != nil || !delState.IsNull() {
		t.Fatalf("Delete did not clear state: %v (err=%v)", delState, err)
	}

	// 9. Read after Delete removes resource cleanly on 404.
	read404, err := server2.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
		TypeName:     v1GenericResourceTypeName,
		CurrentState: v1DynamicValueForTest(t, stateAfterNoop),
	})
	if err != nil || len(read404.Diagnostics) != 0 {
		t.Fatalf("Read on 404 returned error: err=%v diags=%v", err, read404.Diagnostics)
	}
	removedState, err := read404.NewState.Unmarshal(objType)
	if err != nil || !removedState.IsNull() {
		t.Fatalf("Read on 404 did not remove state: %v (err=%v)", removedState, err)
	}
}

func v1ProposedUpdateForTest(t *testing.T, prior, cfg tftypes.Value) tftypes.Value {
	t.Helper()
	var priorAttrs, cfgAttrs map[string]tftypes.Value
	if err := prior.As(&priorAttrs); err != nil {
		t.Fatal(err)
	}
	if err := cfg.As(&cfgAttrs); err != nil {
		t.Fatal(err)
	}
	merged := make(map[string]tftypes.Value, len(cfgAttrs))
	for k, v := range cfgAttrs {
		switch k {
		case "id", "generation", "confirmed_generation", "phase", "observed_json", "output_json", "last_operation", "last_error_code", "last_error_message":
			merged[k] = tftypes.NewValue(v.Type(), tftypes.UnknownValue)
		case "client_reference", "offering_id", "offering_revision", "allowance_id", "private_input_nonce":
			if v.IsNull() {
				merged[k] = tftypes.NewValue(v.Type(), tftypes.UnknownValue)
			} else {
				merged[k] = v
			}
		default:
			merged[k] = v
		}
	}
	return tftypes.NewValue(cfg.Type(), merged)
}

func TestV1GenericResourceValidationAndFailClosed(t *testing.T) {
	ctx := t.Context()
	schemaResp := v1SchemaForTest(t, newV1GenericResource())
	objType := schemaResp.Schema.Type().TerraformType(ctx)
	nullState := tftypes.NewValue(objType, nil)

	host := newFakeV1Host("https://host.example/api", "token", true, false)
	host.addForm(testPostgresFormURL, true, false) // privateInputs: false
	httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		host.ServeHTTP(rec, req)
		return rec.Result(), nil
	})}

	server := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
		"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
		"token":               tftypes.NewValue(tftypes.String, "token"),
		"runtime_input_nonce": tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA"),
		"runtime_inputs": tftypes.NewValue(
			tftypes.Map{ElementType: tftypes.String},
			map[string]tftypes.Value{"SIBLING_SECRET": tftypes.NewValue(tftypes.String, "secret-for-sibling")},
		),
	})

	// 1. Invalid form URLs rejected by ValidateResourceConfig.
	for _, badForm := range []string{
		"",
		"not-a-url",
		"http://db.forms.example/forms/PostgresDatabase/1.0.0/",
		"http://127.0.0.1:8787/forms/PostgresDatabase/1.0.0/",
		"https://db.forms.example",
		"https://db.forms.example/forms/PostgresDatabase/1.0.0/?v=1",
		"https://db.forms.example/forms/PostgresDatabase/1.0.0/#frag",
		"https://user@db.forms.example/forms/PostgresDatabase/1.0.0/",
		"https://db.forms.example/forms/../PostgresDatabase/1.0.0/",
	} {
		t.Run("invalid_form_"+badForm, func(t *testing.T) {
			cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
				"form": tftypes.NewValue(tftypes.String, badForm),
				"name": tftypes.NewValue(tftypes.String, "valid-name"),
			})
			valResp, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
				TypeName: v1GenericResourceTypeName,
				Config:   v1DynamicValueForTest(t, cfg),
			})
			if err != nil || len(valResp.Diagnostics) == 0 {
				t.Fatalf("invalid form %q was accepted by ValidateResourceConfig: err=%v diags=%v", badForm, err, valResp.Diagnostics)
			}
		})
	}

	// 2. Non-object or malformed spec_json rejected fail-closed.
	for _, badSpec := range []string{
		"[]",
		`"hello"`,
		"42",
		"true",
		"null",
		"{bad json",
		`{"dup":1,"dup":2}`,
	} {
		t.Run("invalid_spec_json_"+badSpec, func(t *testing.T) {
			cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
				"form":      tftypes.NewValue(tftypes.String, testPostgresFormURL),
				"name":      tftypes.NewValue(tftypes.String, "valid-name"),
				"spec_json": tftypes.NewValue(tftypes.String, badSpec),
			})
			valResp, err := server.ValidateResourceConfig(ctx, &tfprotov6.ValidateResourceConfigRequest{
				TypeName: v1GenericResourceTypeName,
				Config:   v1DynamicValueForTest(t, cfg),
			})
			if err != nil || len(valResp.Diagnostics) == 0 {
				t.Fatalf("invalid spec_json %q was accepted: err=%v diags=%v", badSpec, err, valResp.Diagnostics)
			}
		})
	}

	// 3. Unsupported Form rejected fail-closed on Create without calling POST /resources.
	t.Run("unsupported_form_rejected_fail_closed", func(t *testing.T) {
		cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":      tftypes.NewValue(tftypes.String, "https://unknown.forms.example/forms/Missing/1.0.0/"),
			"name":      tftypes.NewValue(tftypes.String, "missing-form"),
			"spec_json": tftypes.NewValue(tftypes.String, "{}"),
		})
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         v1GenericResourceTypeName,
			PriorState:       v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(planResp.Diagnostics) != 0 {
			t.Fatalf("plan failed unexpectedly: err=%v diags=%v", err, planResp.Diagnostics)
		}
		applyResp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName:     v1GenericResourceTypeName,
			PriorState:   v1DynamicValueForTest(t, nullState),
			PlannedState: planResp.PlannedState,
			Config:       v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(applyResp.Diagnostics) == 0 {
			t.Fatalf("unsupported Form should fail closed: err=%v diags=%v", err, applyResp.Diagnostics)
		}
		if !strings.Contains(applyResp.Diagnostics[0].Summary, "Host does not confirm support") {
			t.Fatalf("unexpected diagnostic summary: %q", applyResp.Diagnostics[0].Summary)
		}
		if host.createOps != 0 {
			t.Fatalf("unsupported Form still posted %d creates", host.createOps)
		}
	})

	// 4. Form with privateInputs: false rejects explicit private_input_nonce fail-closed.
	t.Run("private_inputs_unsupported_by_form_rejected", func(t *testing.T) {
		cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":                tftypes.NewValue(tftypes.String, "no-secrets-db"),
			"spec_json":           tftypes.NewValue(tftypes.String, "{}"),
			"private_input_nonce": tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA"),
		})
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         v1GenericResourceTypeName,
			PriorState:       v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(planResp.Diagnostics) != 0 {
			t.Fatalf("plan failed: err=%v diags=%v", err, planResp.Diagnostics)
		}
		applyResp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName:     v1GenericResourceTypeName,
			PriorState:   v1DynamicValueForTest(t, nullState),
			PlannedState: planResp.PlannedState,
			Config:       v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(applyResp.Diagnostics) == 0 || !strings.Contains(applyResp.Diagnostics[0].Summary, "Form does not advertise private inputs") {
			t.Fatalf("expected Form privateInputs rejection, got err=%v diags=%v", err, applyResp.Diagnostics)
		}
	})

	// 5. Omitting private_input_nonce succeeds even when provider carries runtime_inputs for sibling resources.
	t.Run("omitted_private_input_nonce_ignores_sibling_runtime_inputs", func(t *testing.T) {
		cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form": tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name": tftypes.NewValue(tftypes.String, "public-only-db"),
		})
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         v1GenericResourceTypeName,
			PriorState:       v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(planResp.Diagnostics) != 0 {
			t.Fatalf("plan failed: err=%v diags=%v", err, planResp.Diagnostics)
		}
		applyResp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName:     v1GenericResourceTypeName,
			PriorState:   v1DynamicValueForTest(t, nullState),
			PlannedState: planResp.PlannedState,
			Config:       v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(applyResp.Diagnostics) != 0 {
			t.Fatalf("create without private_input_nonce failed: err=%v diags=%v", err, applyResp.Diagnostics)
		}
		if host.lastCreateReq == nil || host.lastCreateReq.PrivateInputs != nil {
			t.Fatalf("omitted private_input_nonce should not send privateInputs: %+v", host.lastCreateReq)
		}
	})

	// 6. Mismatched private_input_nonce rejected in ModifyPlan.
	t.Run("mismatched_nonce_rejected", func(t *testing.T) {
		cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":                tftypes.NewValue(tftypes.String, "bad-nonce-db"),
			"private_input_nonce": tftypes.NewValue(tftypes.String, "CCCCCCCCCCCCCCCCCCCCCC"),
		})
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         v1GenericResourceTypeName,
			PriorState:       v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(planResp.Diagnostics) == 0 || !strings.Contains(planResp.Diagnostics[0].Summary, "Private input nonce mismatch") {
			t.Fatalf("expected nonce mismatch error, got err=%v diags=%v", err, planResp.Diagnostics)
		}
	})
}

func TestV1GenericResourceImmutableFormRequiresReplaceAndCrashRecovery(t *testing.T) {
	ctx := t.Context()
	schemaResp := v1SchemaForTest(t, newV1GenericResource())
	objType := schemaResp.Schema.Type().TerraformType(ctx)
	nullState := tftypes.NewValue(objType, nil)

	t.Run("immutable_form_plans_replace_on_spec_change_not_billing", func(t *testing.T) {
		host := newFakeV1Host("https://host.example/api", "token", false, true)
		host.addForm(testImmutableForm, false, false) // update: false!
		host.addOffering(testV1Offering("snap-a", "rev-1", testImmutableForm, "free"))
		host.addOffering(testV1Offering("snap-b", "rev-1", testImmutableForm, "free"))
		httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			host.ServeHTTP(rec, req)
			return rec.Result(), nil
		})}
		server := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
			"token":    tftypes.NewValue(tftypes.String, "token"),
		})

		cfg1 := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":        tftypes.NewValue(tftypes.String, testImmutableForm),
			"name":        tftypes.NewValue(tftypes.String, "snap-1"),
			"spec_json":   tftypes.NewValue(tftypes.String, `{"digest":"sha256:aaa"}`),
			"offering_id": tftypes.NewValue(tftypes.String, "snap-a"),
		})
		plan1, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg1), Config: v1DynamicValueForTest(t, cfg1),
		})
		if err != nil || len(plan1.Diagnostics) != 0 {
			t.Fatalf("plan1: err=%v diags=%v", err, plan1.Diagnostics)
		}
		apply1, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			PlannedState: plan1.PlannedState, Config: v1DynamicValueForTest(t, cfg1),
		})
		if err != nil || len(apply1.Diagnostics) != 0 {
			t.Fatalf("apply1: err=%v diags=%v", err, apply1.Diagnostics)
		}
		state1, err := apply1.NewState.Unmarshal(objType)
		if err != nil {
			t.Fatal(err)
		}

		// Spec change on update:false Form must plan RequiresReplace on spec_json!
		cfgSpecChange := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":        tftypes.NewValue(tftypes.String, testImmutableForm),
			"name":        tftypes.NewValue(tftypes.String, "snap-1"),
			"spec_json":   tftypes.NewValue(tftypes.String, `{"digest":"sha256:bbb"}`),
			"offering_id": tftypes.NewValue(tftypes.String, "snap-a"),
		})
		planSpec, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, state1),
			ProposedNewState: v1DynamicValueForTest(t, v1ProposedUpdateForTest(t, state1, cfgSpecChange)),
			Config:           v1DynamicValueForTest(t, cfgSpecChange),
		})
		if err != nil || len(planSpec.Diagnostics) != 0 {
			t.Fatalf("planSpec: err=%v diags=%v", err, planSpec.Diagnostics)
		}
		wantPath := tftypes.NewAttributePath().WithAttributeName("spec_json")
		if len(planSpec.RequiresReplace) != 1 || !planSpec.RequiresReplace[0].Equal(wantPath) {
			t.Fatalf("immutable Form spec change RequiresReplace = %v, want [%v]", planSpec.RequiresReplace, wantPath)
		}

		// Billing-only change on update:false Form stays in-place!
		cfgBillingChange := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":        tftypes.NewValue(tftypes.String, testImmutableForm),
			"name":        tftypes.NewValue(tftypes.String, "snap-1"),
			"spec_json":   tftypes.NewValue(tftypes.String, `{"digest":"sha256:aaa"}`),
			"offering_id": tftypes.NewValue(tftypes.String, "snap-b"),
		})
		planBilling, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, state1),
			ProposedNewState: v1DynamicValueForTest(t, v1ProposedUpdateForTest(t, state1, cfgBillingChange)),
			Config:           v1DynamicValueForTest(t, cfgBillingChange),
		})
		if err != nil || len(planBilling.Diagnostics) != 0 || len(planBilling.RequiresReplace) != 0 {
			t.Fatalf("billing-only change on immutable Form should stay in-place: err=%v diags=%v replace=%v", err, planBilling.Diagnostics, planBilling.RequiresReplace)
		}
	})

	t.Run("create_crash_recovery_via_client_reference", func(t *testing.T) {
		const now = "2026-12-06T12:00:00Z"
		var creates, opLookups int
		var capturedRef, firstKey string
		httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "GET /api/forms":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`, testPostgresFormURL)), nil
			case "POST /api/resources":
				creates++
				var input hostv1.CreateResourceRequest
				if err := json.NewDecoder(req.Body).Decode(&input); err != nil || input.ClientReference == nil {
					return nil, errors.New("missing clientReference")
				}
				if creates == 1 {
					capturedRef = *input.ClientReference
					firstKey = req.Header.Get("Idempotency-Key")
				} else if req.Header.Get("Idempotency-Key") != firstKey || *input.ClientReference != capturedRef {
					t.Errorf("replay altered key/ref")
				}
				return v1HTTPResponse(http.StatusBadGateway, ""), nil
			case "GET /api/operations":
				opLookups++
				if req.URL.Query().Get("clientReference") != capturedRef {
					t.Errorf("unexpected clientReference filter %q, want %q", req.URL.Query().Get("clientReference"), capturedRef)
				}
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"id":"op-rec","resourceUid":"uid-rec","clientReference":%q,"action":"create","generation":1,"status":"pending","reconciling":false,"effect":"none","createdAt":%q,"updatedAt":%q}],"nextCursor":null}`, capturedRef, now, now)), nil
			case "GET /api/operations/op-rec":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"id":"op-rec","resourceUid":"uid-rec","clientReference":%q,"action":"create","generation":1,"status":"succeeded","reconciling":false,"effect":"complete","createdAt":%q,"updatedAt":%q}`, capturedRef, now, now)), nil
			case "GET /api/resources/uid-rec":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"uid":"uid-rec","form":%q,"name":"recovered-db","clientReference":%q,"generation":1,"confirmed":{"generation":1,"spec":{"storageGb":20}},"observedAt":null,"phase":"idle","spec":{"storageGb":20},"observed":{},"output":{"ready":true},"lastOperation":"op-rec","lastError":null,"createdAt":%q}`, testPostgresFormURL, capturedRef, now)), nil
			default:
				return v1HTTPResponse(http.StatusNotFound, `{}`), nil
			}
		})}
		server := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
		})
		cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":      tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":      tftypes.NewValue(tftypes.String, "recovered-db"),
			"spec_json": tftypes.NewValue(tftypes.String, `{"storageGb":20}`),
		})
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg), Config: v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(planResp.Diagnostics) != 0 {
			t.Fatalf("plan failed: err=%v diags=%v", err, planResp.Diagnostics)
		}
		applyResp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			PlannedState: planResp.PlannedState, Config: v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(applyResp.Diagnostics) != 0 {
			t.Fatalf("crash recovery failed: err=%v diags=%v", err, applyResp.Diagnostics)
		}
		if creates != 2 || opLookups != 1 {
			t.Fatalf("expected 2 creates + 1 operation lookup, got creates=%d lookups=%d", creates, opLookups)
		}
		gotState, err := applyResp.NewState.Unmarshal(objType)
		if err != nil {
			t.Fatal(err)
		}
		if gotUID, _ := v1AttrString(t, gotState, "id"); gotUID != "uid-rec" {
			t.Fatalf("recovered UID = %q, want uid-rec", gotUID)
		}
	})

	t.Run("failed_update_projects_confirmed_spec_and_redacts_secrets", func(t *testing.T) {
		const (
			now    = "2026-12-06T12:00:00Z"
			nonce1 = "AAAAAAAAAAAAAAAAAAAAAA"
			nonce2 = "AgICAgICAgICAgICAgICAg"
			secret = "super-sensitive-rotated-token"
		)
		confirmedSpec := map[string]any{"storageGb": json.Number("20")}
		failedSpec := map[string]any{"storageGb": json.Number("40")}
		httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "GET /api/forms":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":true,"interfaces":[]}],"nextCursor":null}`, testPostgresFormURL)), nil
			case "PUT /api/resources/db-1":
				return v1HTTPResponse(http.StatusAccepted, fmt.Sprintf(`{"id":"op-fail","resourceUid":"db-1","action":"update","generation":2,"status":"pending","reconciling":true,"effect":"unknown","createdAt":%q,"updatedAt":%q}`, now, now)), nil
			case "GET /api/operations/op-fail":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"id":"op-fail","resourceUid":"db-1","action":"update","generation":2,"status":"failed","reconciling":false,"effect":"partial","error":{"code":"apply_failed","message":"failed with secret %s"},"createdAt":%q,"updatedAt":%q}`, secret, now, now)), nil
			case "GET /api/resources/db-1":
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, hostv1.Resource{
					UID: "db-1", Form: testPostgresFormURL, Name: "orders-db", Generation: 2,
					Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: confirmedSpec},
					Phase:     "error", Spec: failedSpec, Observed: map[string]any{}, Output: map[string]any{},
					LastOperation: "op-fail",
					LastError:     &hostv1.ResourceError{Code: "apply_failed", Message: "failed with secret " + secret, Action: "update", Effect: "partial", At: now},
					CreatedAt:     now,
				})), nil
			default:
				return v1HTTPResponse(http.StatusNotFound, `{}`), nil
			}
		})}
		server := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
			"runtime_input_nonce": tftypes.NewValue(tftypes.String, nonce2),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{"ADMIN_PASSWORD": tftypes.NewValue(tftypes.String, secret)},
			),
		})
		prior := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"id":                   tftypes.NewValue(tftypes.String, "db-1"),
			"form":                 tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":                 tftypes.NewValue(tftypes.String, "orders-db"),
			"spec_json":            tftypes.NewValue(tftypes.String, `{"storageGb":20}`),
			"private_input_nonce":  tftypes.NewValue(tftypes.String, nonce1),
			"generation":           tftypes.NewValue(tftypes.Number, 1),
			"confirmed_generation": tftypes.NewValue(tftypes.Number, 1),
			"phase":                tftypes.NewValue(tftypes.String, "idle"),
			"observed_json":        tftypes.NewValue(tftypes.String, "{}"),
			"output_json":          tftypes.NewValue(tftypes.String, "{}"),
			"last_operation":       tftypes.NewValue(tftypes.String, "op-1"),
		})
		cfgNext := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":                tftypes.NewValue(tftypes.String, "orders-db"),
			"spec_json":           tftypes.NewValue(tftypes.String, `{"storageGb":40}`),
			"private_input_nonce": tftypes.NewValue(tftypes.String, nonce2),
		})
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, prior),
			ProposedNewState: v1DynamicValueForTest(t, v1ProposedUpdateForTest(t, prior, cfgNext)),
			Config:           v1DynamicValueForTest(t, cfgNext),
		})
		if err != nil || len(planResp.Diagnostics) != 0 {
			t.Fatalf("plan failed: err=%v diags=%v", err, planResp.Diagnostics)
		}
		applyResp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, prior),
			PlannedState: planResp.PlannedState, Config: v1DynamicValueForTest(t, cfgNext),
		})
		if err != nil || len(applyResp.Diagnostics) == 0 {
			t.Fatalf("expected error diagnostics for failed update: err=%v diags=%v", err, applyResp.Diagnostics)
		}
		for _, d := range applyResp.Diagnostics {
			if strings.Contains(d.Detail, secret) || strings.Contains(d.Summary, secret) {
				t.Fatalf("diagnostic leaked private input: %+v", d)
			}
		}
		gotState, err := applyResp.NewState.Unmarshal(objType)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(gotState.String(), secret) {
			t.Fatal("failed update state leaked private input")
		}
		if gotSpec, _ := v1AttrString(t, gotState, "spec_json"); gotSpec != `{"storageGb":20}` {
			t.Fatalf("failed update did not project confirmed spec: got %q", gotSpec)
		}
		if gotNonce, _ := v1AttrString(t, gotState, "private_input_nonce"); gotNonce != nonce1 {
			t.Fatalf("failed update did not preserve prior nonce %q, got %q", nonce1, gotNonce)
		}
		if gotErrMsg, _ := v1AttrString(t, gotState, "last_error_message"); !strings.Contains(gotErrMsg, "[redacted]") {
			t.Fatalf("expected redacted last_error_message, got %q", gotErrMsg)
		}
	})

	t.Run("read_rejects_mismatched_form_from_host", func(t *testing.T) {
		const now = "2026-12-06T12:00:00Z"
		httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "GET /api/resources/db-1":
				return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"uid":"db-1","form":%q,"name":"orders-db","clientReference":null,"generation":1,"confirmed":{"generation":1,"spec":{}},"observedAt":null,"phase":"idle","spec":{},"observed":{},"output":{},"lastOperation":"op-1","lastError":null,"createdAt":%q}`, testRedisFormURL, now)), nil
			default:
				return v1HTTPResponse(http.StatusNotFound, `{}`), nil
			}
		})}
		server := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
		})
		prior := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"id":        tftypes.NewValue(tftypes.String, "db-1"),
			"form":      tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":      tftypes.NewValue(tftypes.String, "orders-db"),
			"spec_json": tftypes.NewValue(tftypes.String, "{}"),
		})
		readResp, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
			TypeName:     v1GenericResourceTypeName,
			CurrentState: v1DynamicValueForTest(t, prior),
		})
		if err != nil || len(readResp.Diagnostics) == 0 || !strings.Contains(readResp.Diagnostics[0].Summary, "different Form") {
			t.Fatalf("expected mismatched Form error on Read, got err=%v diags=%v", err, readResp.Diagnostics)
		}
	})

	t.Run("update_204_noop_rejected_when_private_inputs_sent", func(t *testing.T) {
		const (
			nonce1 = "AAAAAAAAAAAAAAAAAAAAAA"
			nonce2 = "AgICAgICAgICAgICAgICAg"
		)
		host := newFakeV1Host("https://host.example/api", "token", true, false)
		host.addForm(testPostgresFormURL, true, true)
		httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			host.ServeHTTP(rec, req)
			return rec.Result(), nil
		})}
		server1 := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
			"token":               tftypes.NewValue(tftypes.String, "token"),
			"runtime_input_nonce": tftypes.NewValue(tftypes.String, nonce1),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{"ADMIN_PASSWORD": tftypes.NewValue(tftypes.String, "secret-1")},
			),
		})
		cfg1 := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":                tftypes.NewValue(tftypes.String, "noop-secret-db"),
			"spec_json":           tftypes.NewValue(tftypes.String, `{"storageGb":20}`),
			"private_input_nonce": tftypes.NewValue(tftypes.String, nonce1),
		})
		plan1, err := server1.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg1), Config: v1DynamicValueForTest(t, cfg1),
		})
		if err != nil || len(plan1.Diagnostics) != 0 {
			t.Fatalf("plan1: err=%v diags=%v", err, plan1.Diagnostics)
		}
		apply1, err := server1.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			PlannedState: plan1.PlannedState, Config: v1DynamicValueForTest(t, cfg1),
		})
		if err != nil || len(apply1.Diagnostics) != 0 {
			t.Fatalf("apply1: err=%v diags=%v", err, apply1.Diagnostics)
		}
		state1, err := apply1.NewState.Unmarshal(objType)
		if err != nil {
			t.Fatal(err)
		}

		// Force Host to erroneously return 204 when privateInputs are rotated.
		host.forceNoOpOnPut = true
		server2 := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
			"token":               tftypes.NewValue(tftypes.String, "token"),
			"runtime_input_nonce": tftypes.NewValue(tftypes.String, nonce2),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{"ADMIN_PASSWORD": tftypes.NewValue(tftypes.String, "secret-2")},
			),
		})
		cfg2 := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":                tftypes.NewValue(tftypes.String, "noop-secret-db"),
			"spec_json":           tftypes.NewValue(tftypes.String, `{"storageGb":20}`),
			"private_input_nonce": tftypes.NewValue(tftypes.String, nonce2),
		})
		plan2, err := server2.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, state1),
			ProposedNewState: v1DynamicValueForTest(t, v1ProposedUpdateForTest(t, state1, cfg2)),
			Config:           v1DynamicValueForTest(t, cfg2),
		})
		if err != nil || len(plan2.Diagnostics) != 0 {
			t.Fatalf("plan2: err=%v diags=%v", err, plan2.Diagnostics)
		}
		apply2, err := server2.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, state1),
			PlannedState: plan2.PlannedState, Config: v1DynamicValueForTest(t, cfg2),
		})
		if err != nil || len(apply2.Diagnostics) == 0 || !strings.Contains(apply2.Diagnostics[0].Detail, "private input update") {
			t.Fatalf("expected 204 privateInputs rejection, got err=%v diags=%v", err, apply2.Diagnostics)
		}
	})
}

func TestV1GenericResourceMultiHostCompositionWithOpenTofu(t *testing.T) {
	tofu, err := exec.LookPath("tofu")
	if err != nil {
		t.Skip("OpenTofu is unavailable on PATH")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	// Build the shipping root provider binary into a temp directory for dev_overrides.
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	binPath := filepath.Join(binDir, "terraform-provider-takoform")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-buildvcs=false", "-o", binPath, ".")
	buildCmd.Dir = repoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build provider binary: %v\n%s", err, out)
	}

	// Start TWO independent Takoform v1 Hosts (simulating Takoserver Cloud + Self-Hosted Takoserver).
	var cloudHost, selfHost *fakeV1Host
	cloudSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cloudHost.ServeHTTP(w, r)
	}))
	defer cloudSrv.Close()
	cloudHost = newFakeV1Host(cloudSrv.URL+"/api", "cloud-token", false, false)
	cloudHost.addForm(edgev1.ModuleWorkerURL, false, false)
	cloudHost.addForm(testPostgresFormURL, true, false)
	cloudHost.outputBuilder = func(form, uid, name string, spec map[string]any) map[string]any {
		if form == testPostgresFormURL {
			return map[string]any{
				"host": name + ".cloud.internal",
				"port": json.Number("5432"),
			}
		}
		return map[string]any{}
	}

	selfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		selfHost.ServeHTTP(w, r)
	}))
	defer selfSrv.Close()
	selfHost = newFakeV1Host(selfSrv.URL+"/api", "selfhost-token", true, false)
	selfHost.addForm(testRedisFormURL, true, true)
	selfHost.outputBuilder = func(form, uid, name string, spec map[string]any) map[string]any {
		return map[string]any{
			"endpoint":       fmt.Sprintf("rediss://%s.selfhost.internal:6379", name),
			"upstreamDbHost": spec["upstreamDbHost"],
		}
	}

	// Write a temporary OpenTofu CLI config with dev_overrides so no Registry network access is needed.
	workDir := t.TempDir()
	cliConfig := filepath.Join(workDir, "dev.tfrc")
	cliConfigBody := fmt.Sprintf(`provider_installation {
  dev_overrides {
    "registry.terraform.io/tako0614/takoform" = %q
  }
  direct {}
}
`, binDir)
	if err := os.WriteFile(cliConfig, []byte(cliConfigBody), 0o600); err != nil {
		t.Fatal(err)
	}

	const (
		nonce        = "AAAAAAAAAAAAAAAAAAAAAA"
		redisSecret  = "ultra-secret-redis-auth-token"
		storageInit  = 20
		storageNext  = 50
		memoryInitMb = 512
		memoryNextMb = 1024
	)

	writeMainTF := func(storageGb, memoryMb int, formattedSpec bool) {
		t.Helper()
		pgSpecExpr := fmt.Sprintf(`jsonencode({
    engine    = "postgres"
    storageGb = %d
  })`, storageGb)
		if formattedSpec {
			// Intentionally reverse key order and add whitespace to verify zero-drift semantic equality.
			pgSpecExpr = fmt.Sprintf(`<<-JSON
  {
    "storageGb": %d.0,
    "engine": "postgres"
  }
  JSON`, storageGb)
		}
		hcl := fmt.Sprintf(`terraform {
  required_providers {
    takoform = {
      source  = "registry.terraform.io/tako0614/takoform"
      version = "~> 5.0"
    }
  }
}

provider "takoform" {
  alias                   = "cloud"
  endpoint                = %q
  token                   = "cloud-token"
  allow_insecure_loopback = true
}

provider "takoform" {
  alias                   = "selfhost"
  endpoint                = %q
  token                   = "selfhost-token"
  allow_insecure_loopback = true
  runtime_input_nonce     = %q
  runtime_inputs = {
    REDIS_AUTH = %q
  }
}

# Typed Edge Form on Host 1 (cloud)
resource "takoform_module_worker" "api" {
  provider = takoform.cloud
  name     = "edge-api"
}

# Third-party Form on Host 1 (cloud)
resource "takoform_resource" "postgres" {
  provider  = takoform.cloud
  form      = %q
  name      = "primary-db"
  spec_json = %s
}

# Third-party Form on Host 2 (selfhost) consuming outputs from Host 1 resources
resource "takoform_resource" "redis" {
  provider            = takoform.selfhost
  form                = %q
  name                = "session-cache"
  private_input_nonce = %q
  spec_json = jsonencode({
    upstreamDbHost = jsondecode(takoform_resource.postgres.output_json).host
    workerUid      = takoform_module_worker.api.id
    maxMemoryMb    = %d
  })
}

output "composed_summary" {
  value = {
    worker_uid     = takoform_module_worker.api.id
    postgres_uid   = takoform_resource.postgres.id
    postgres_host  = jsondecode(takoform_resource.postgres.output_json).host
    redis_uid      = takoform_resource.redis.id
    redis_endpoint = jsondecode(takoform_resource.redis.output_json).endpoint
    redis_upstream = jsondecode(takoform_resource.redis.output_json).upstreamDbHost
  }
}
`, cloudSrv.URL, selfSrv.URL, nonce, redisSecret, testPostgresFormURL, pgSpecExpr, testRedisFormURL, nonce, memoryMb)
		if err := os.WriteFile(filepath.Join(workDir, "main.tf"), []byte(hcl), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	runTofu := func(args ...string) (string, int, error) {
		t.Helper()
		cmd := exec.CommandContext(ctx, tofu, args...)
		cmd.Dir = workDir
		cmd.Env = append(os.Environ(),
			"TF_CLI_CONFIG_FILE="+cliConfig,
			"TF_IN_AUTOMATION=1",
		)
		out, err := cmd.CombinedOutput()
		exitCode := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else {
				exitCode = -1
			}
		}
		return string(out), exitCode, err
	}

	// 1. Initial apply across BOTH aliased providers (cloud + selfhost).
	writeMainTF(storageInit, memoryInitMb, false)
	if out, _, err := runTofu("apply", "-auto-approve", "-no-color"); err != nil {
		t.Fatalf("tofu apply failed: %v\n%s", err, out)
	}

	// Verify composed outputs cross Host boundaries cleanly.
	outJSON, _, err := runTofu("output", "-json")
	if err != nil {
		t.Fatalf("tofu output failed: %v\n%s", err, outJSON)
	}
	var outputs struct {
		ComposedSummary struct {
			Value struct {
				WorkerUID     string `json:"worker_uid"`
				PostgresUID   string `json:"postgres_uid"`
				PostgresHost  string `json:"postgres_host"`
				RedisUID      string `json:"redis_uid"`
				RedisEndpoint string `json:"redis_endpoint"`
				RedisUpstream string `json:"redis_upstream"`
			} `json:"value"`
		} `json:"composed_summary"`
	}
	if err := json.Unmarshal([]byte(outJSON), &outputs); err != nil {
		t.Fatalf("decode tofu output: %v\n%s", err, outJSON)
	}
	got := outputs.ComposedSummary.Value
	if got.PostgresHost != "primary-db.cloud.internal" || got.RedisUpstream != "primary-db.cloud.internal" {
		t.Fatalf("cross-host reference mismatch: %+v", got)
	}
	if got.RedisEndpoint != "rediss://session-cache.selfhost.internal:6379" || got.WorkerUID == "" || got.PostgresUID == "" || got.RedisUID == "" {
		t.Fatalf("unexpected composed outputs: %+v", got)
	}

	// Verify secret NEVER appears in terraform.tfstate!
	stateBytes, err := os.ReadFile(filepath.Join(workDir, "terraform.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stateBytes), redisSecret) {
		t.Fatal("private input leaked into terraform.tfstate")
	}

	// 2. Reformat spec_json (different key order, whitespace, 20.0 vs 20) -> ZERO DRIFT (exit code 0)!
	writeMainTF(storageInit, memoryInitMb, true)
	if out, code, err := runTofu("plan", "-detailed-exitcode", "-no-color"); code != 0 || err != nil {
		t.Fatalf("expected zero-drift plan (exit 0) for semantically equal spec_json, got code=%d err=%v\n%s", code, err, out)
	}

	// 3. In-place update across BOTH Hosts -> succeeds and then zero-drift plan!
	writeMainTF(storageNext, memoryNextMb, true)
	if out, _, err := runTofu("apply", "-auto-approve", "-no-color"); err != nil {
		t.Fatalf("in-place update apply failed: %v\n%s", err, out)
	}
	if out, code, err := runTofu("plan", "-detailed-exitcode", "-no-color"); code != 0 || err != nil {
		t.Fatalf("expected zero-drift plan after update, got code=%d err=%v\n%s", code, err, out)
	}

	// 4. Import by pure UID on aliased provider -> zero-drift plan!
	if out, _, err := runTofu("state", "rm", "-no-color", "takoform_resource.postgres"); err != nil {
		t.Fatalf("tofu state rm failed: %v\n%s", err, out)
	}
	if out, _, err := runTofu("import", "-no-color", "takoform_resource.postgres", got.PostgresUID); err != nil {
		t.Fatalf("tofu import failed: %v\n%s", err, out)
	}
	if out, code, err := runTofu("plan", "-detailed-exitcode", "-no-color"); code != 0 || err != nil {
		t.Fatalf("expected zero-drift plan after import with reformatted spec_json, got code=%d err=%v\n%s", code, err, out)
	}

	// 5. Destroy cleans up both Hosts.
	if out, _, err := runTofu("destroy", "-auto-approve", "-no-color"); err != nil {
		t.Fatalf("tofu destroy failed: %v\n%s", err, out)
	}
	cloudHost.mu.Lock()
	cloudRemaining := len(cloudHost.resources)
	cloudHost.mu.Unlock()
	selfHost.mu.Lock()
	selfRemaining := len(selfHost.resources)
	selfHost.mu.Unlock()
	if cloudRemaining != 0 || selfRemaining != 0 {
		t.Fatalf("resources remained after destroy: cloud=%d selfhost=%d", cloudRemaining, selfRemaining)
	}
}

func TestV1GenericResourceRequiredSensitiveVarsFilteringAndMultiHostProtocolV6(t *testing.T) {
	ctx := t.Context()
	schemaResp := v1SchemaForTest(t, newV1GenericResource())
	objType := schemaResp.Schema.Type().TerraformType(ctx)
	nullState := tftypes.NewValue(objType, nil)

	const nonce = "AAAAAAAAAAAAAAAAAAAAAA"

	t.Run("filters_runtime_inputs_when_spec_declares_requiredSensitiveVars", func(t *testing.T) {
		host := newFakeV1Host("https://host.example/api", "token", true, false)
		host.addForm(testPostgresFormURL, true, true)
		httpClient := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			host.ServeHTTP(rec, req)
			return rec.Result(), nil
		})}
		server := v1ProtoServerForTest(t, httpClient, map[string]tftypes.Value{
			"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
			"token":               tftypes.NewValue(tftypes.String, "token"),
			"runtime_input_nonce": tftypes.NewValue(tftypes.String, nonce),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{
					"DB_PASSWORD":  tftypes.NewValue(tftypes.String, "db-secret"),
					"OTHER_SECRET": tftypes.NewValue(tftypes.String, "do-not-send"),
				},
			),
		})
		cfg := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":                tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":                tftypes.NewValue(tftypes.String, "filtered-db"),
			"spec_json":           tftypes.NewValue(tftypes.String, `{"requiredSensitiveVars":["DB_PASSWORD"]}`),
			"private_input_nonce": tftypes.NewValue(tftypes.String, nonce),
		})
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfg), Config: v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(planResp.Diagnostics) != 0 {
			t.Fatalf("plan failed: err=%v diags=%v", err, planResp.Diagnostics)
		}
		applyResp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			PlannedState: planResp.PlannedState, Config: v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(applyResp.Diagnostics) != 0 {
			t.Fatalf("apply failed: err=%v diags=%v", err, applyResp.Diagnostics)
		}
		if host.lastCreateReq == nil || host.lastCreateReq.PrivateInputs == nil {
			t.Fatal("missing privateInputs on Create")
		}
		gotInputs := *host.lastCreateReq.PrivateInputs
		if len(gotInputs) != 1 || gotInputs["DB_PASSWORD"] != "db-secret" {
			t.Fatalf("expected only declared DB_PASSWORD, got %+v", gotInputs)
		}
	})

	t.Run("multi_host_protocol_v6_cross_reference", func(t *testing.T) {
		hostA := newFakeV1Host("https://cloud.example/api", "token-a", false, false)
		hostA.addForm(testPostgresFormURL, true, false)
		hostA.outputBuilder = func(form, uid, name string, spec map[string]any) map[string]any {
			return map[string]any{"host": name + ".cloud.example"}
		}
		hostB := newFakeV1Host("https://selfhost.example/api", "token-b", false, false)
		hostB.addForm(testRedisFormURL, true, false)
		hostB.outputBuilder = func(form, uid, name string, spec map[string]any) map[string]any {
			return map[string]any{"upstream": spec["upstreamHost"]}
		}

		clientA := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			hostA.ServeHTTP(rec, req)
			return rec.Result(), nil
		})}
		clientB := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			hostB.ServeHTTP(rec, req)
			return rec.Result(), nil
		})}

		serverA := v1ProtoServerForTest(t, clientA, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://cloud.example"),
			"token":    tftypes.NewValue(tftypes.String, "token-a"),
		})
		serverB := v1ProtoServerForTest(t, clientB, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://selfhost.example"),
			"token":    tftypes.NewValue(tftypes.String, "token-b"),
		})

		cfgA := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":      tftypes.NewValue(tftypes.String, testPostgresFormURL),
			"name":      tftypes.NewValue(tftypes.String, "db-a"),
			"spec_json": tftypes.NewValue(tftypes.String, `{"engine":"postgres"}`),
		})
		planA, err := serverA.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfgA), Config: v1DynamicValueForTest(t, cfgA),
		})
		if err != nil || len(planA.Diagnostics) != 0 {
			t.Fatalf("planA: err=%v diags=%v", err, planA.Diagnostics)
		}
		applyA, err := serverA.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			PlannedState: planA.PlannedState, Config: v1DynamicValueForTest(t, cfgA),
		})
		if err != nil || len(applyA.Diagnostics) != 0 {
			t.Fatalf("applyA: err=%v diags=%v", err, applyA.Diagnostics)
		}
		stateA, err := applyA.NewState.Unmarshal(objType)
		if err != nil {
			t.Fatal(err)
		}
		outJSONA, _ := v1AttrString(t, stateA, "output_json")
		var outA map[string]any
		if err := json.Unmarshal([]byte(outJSONA), &outA); err != nil {
			t.Fatalf("decode output_json A: %v", err)
		}

		specBBytes, _ := json.Marshal(map[string]any{"upstreamHost": outA["host"]})
		cfgB := v1GenericRawConfig(t, schemaResp, map[string]tftypes.Value{
			"form":      tftypes.NewValue(tftypes.String, testRedisFormURL),
			"name":      tftypes.NewValue(tftypes.String, "cache-b"),
			"spec_json": tftypes.NewValue(tftypes.String, string(specBBytes)),
		})
		planB, err := serverB.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			ProposedNewState: v1DynamicValueForTest(t, cfgB), Config: v1DynamicValueForTest(t, cfgB),
		})
		if err != nil || len(planB.Diagnostics) != 0 {
			t.Fatalf("planB: err=%v diags=%v", err, planB.Diagnostics)
		}
		applyB, err := serverB.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName: v1GenericResourceTypeName, PriorState: v1DynamicValueForTest(t, nullState),
			PlannedState: planB.PlannedState, Config: v1DynamicValueForTest(t, cfgB),
		})
		if err != nil || len(applyB.Diagnostics) != 0 {
			t.Fatalf("applyB: err=%v diags=%v", err, applyB.Diagnostics)
		}
		stateB, err := applyB.NewState.Unmarshal(objType)
		if err != nil {
			t.Fatal(err)
		}
		outJSONB, _ := v1AttrString(t, stateB, "output_json")
		if !strings.Contains(outJSONB, `"upstream":"db-a.cloud.example"`) {
			t.Fatalf("Host B output did not propagate Host A output: %s", outJSONB)
		}
	})

	t.Run("multi_provider_composition_example_uses_aliased_hosts_and_peer_providers", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Clean("../../examples/multi-provider-composition/main.tf"))
		if err != nil {
			t.Fatalf("read multi-provider composition example: %v", err)
		}
		text := string(raw)
		for _, required := range []string{
			`registry.terraform.io/tako0614/takoform`,
			`registry.terraform.io/hashicorp/aws`,
			`registry.terraform.io/cloudflare/cloudflare`,
			`registry.terraform.io/hashicorp/random`,
			`alias    = "cloud"`,
			`alias               = "selfhost"`,
			`resource "takoform_resource" "postgres"`,
			`resource "takoform_resource" "redis"`,
			`resource "takoform_module_worker" "api"`,
			`jsondecode(takoform_resource.postgres.output_json)`,
		} {
			if !strings.Contains(text, required) {
				t.Errorf("examples/multi-provider-composition/main.tf missing %q", required)
			}
		}
	})
}
