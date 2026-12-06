package provider

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	frameworkprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	providerschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	frameworkresource "github.com/hashicorp/terraform-plugin-framework/resource"
	resourceschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

type v1RoundTripFunc func(*http.Request) (*http.Response, error)

func (f v1RoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func v1HTTPResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

func v1SchemaForTest(t *testing.T, candidate frameworkresource.Resource) frameworkresource.SchemaResponse {
	t.Helper()
	var got frameworkresource.SchemaResponse
	candidate.Schema(context.Background(), frameworkresource.SchemaRequest{}, &got)
	if got.Diagnostics.HasError() {
		t.Fatalf("resource schema: %v", got.Diagnostics)
	}
	return got
}

func v1ProviderSchemaForTest(t *testing.T, candidate frameworkprovider.Provider) frameworkprovider.SchemaResponse {
	t.Helper()
	var got frameworkprovider.SchemaResponse
	candidate.Schema(context.Background(), frameworkprovider.SchemaRequest{}, &got)
	if got.Diagnostics.HasError() {
		t.Fatalf("provider schema: %v", got.Diagnostics)
	}
	return got
}

func TestV1RegistersExactlyTheEighteenEdgeForms(t *testing.T) {
	candidate := NewV1("test")()
	got := map[string]string{}
	for _, factory := range candidate.Resources(context.Background()) {
		resource := factory()
		var metadata frameworkresource.MetadataResponse
		resource.Metadata(context.Background(), frameworkresource.MetadataRequest{ProviderTypeName: "takoform"}, &metadata)
		if _, duplicate := got[metadata.TypeName]; duplicate {
			t.Fatalf("duplicate v1 resource type %q", metadata.TypeName)
		}
		var schemaResponse frameworkresource.SchemaResponse
		resource.Schema(context.Background(), frameworkresource.SchemaRequest{}, &schemaResponse)
		if schemaResponse.Diagnostics.HasError() {
			t.Fatalf("%s schema: %v", metadata.TypeName, schemaResponse.Diagnostics)
		}
		if schemaResponse.Schema.Version != v1SchemaVersion {
			t.Errorf("%s schema version = %d, want %d", metadata.TypeName, schemaResponse.Schema.Version, v1SchemaVersion)
		}
		got[metadata.TypeName] = schemaResponse.Schema.Description
	}
	if len(got) != 19 {
		t.Fatalf("v1 resource count = %d, want 19 (18 Edge Forms + takoform_resource): %v", len(got), got)
	}
	if description, found := got[v1GenericResourceTypeName]; !found || strings.TrimSpace(description) == "" {
		t.Errorf("generic resource %q missing or has empty description", v1GenericResourceTypeName)
	}
	for _, formURL := range edgev1.URLs() {
		name, ok := edgev1.TerraformTypeName(formURL)
		if !ok {
			t.Fatalf("catalog URL %q has no Terraform type", formURL)
		}
		if description, found := got[name]; !found || !strings.Contains(description, formURL) {
			t.Errorf("resource %q does not identify exact catalog Form %q (description %q)", name, formURL, description)
		}
	}
}

func TestV1TypedSpecValidationRejectsInvalidPublishedFormInput(t *testing.T) {
	var candidate *v1Resource
	for _, factory := range NewV1("test")().Resources(context.Background()) {
		resource, ok := factory().(*v1Resource)
		if !ok {
			continue
		}
		if resource.def.form == edgev1.WorkerCustomDomainURL {
			candidate = resource
			break
		}
	}
	if candidate == nil {
		t.Fatal("WorkerCustomDomain exact Form is missing")
	}
	schemaResponse := v1SchemaForTest(t, candidate)
	spec := schemaResponse.Schema.Attributes["spec"].(resourceschema.SingleNestedAttribute)
	worker := spec.Attributes["worker"].(resourceschema.SingleNestedAttribute)
	workerValue := types.ObjectValueMust(
		map[string]attr.Type{"resource_uid": worker.Attributes["resource_uid"].GetType()},
		map[string]attr.Value{"resource_uid": types.StringValue("worker-123")},
	)
	valid := types.ObjectValueMust(
		map[string]attr.Type{"worker": spec.Attributes["worker"].GetType(), "hostname": spec.Attributes["hostname"].GetType()},
		map[string]attr.Value{"worker": workerValue, "hostname": v1HostnameSemanticStringValue{StringValue: types.StringValue("api.example.com")}},
	)
	if _, err := v1SpecFromValue(context.Background(), valid, candidate.def); err != nil {
		t.Fatalf("valid typed WorkerCustomDomain spec rejected: %v", err)
	}
	invalid := types.ObjectValueMust(
		map[string]attr.Type{"worker": spec.Attributes["worker"].GetType(), "hostname": spec.Attributes["hostname"].GetType()},
		map[string]attr.Value{"worker": workerValue, "hostname": v1HostnameSemanticStringValue{StringValue: types.StringValue("not a valid hostname")}},
	)
	if _, err := v1SpecFromValue(context.Background(), invalid, candidate.def); err == nil {
		t.Fatal("invalid published WorkerCustomDomain hostname was accepted")
	}
}

func TestV1HasNoSpaceConfigurationOrResourceAttribute(t *testing.T) {
	providerSchema := v1ProviderSchemaForTest(t, NewV1("test")())
	if _, exists := providerSchema.Schema.Attributes["space"]; exists {
		t.Fatal("v1 provider exposes a Space selector; the Host v1 contract has no Space field")
	}
	for _, factory := range NewV1("test")().Resources(context.Background()) {
		resource := factory()
		var metadata frameworkresource.MetadataResponse
		resource.Metadata(context.Background(), frameworkresource.MetadataRequest{}, &metadata)
		schemaResponse := v1SchemaForTest(t, resource)
		if _, exists := schemaResponse.Schema.Attributes["space"]; exists {
			t.Errorf("%s exposes a Space selector", metadata.TypeName)
		}
	}
}

const v1TestDiscovery = `{"api":"takoform.com/v1","baseUrl":"https://host.example/api","authentication":{"schemes":["Bearer"]},"publicForms":true,"login":false,"privateInputs":true,"extensions":{},"limits":{"maxRequestBytes":4096,"maxPageSize":25,"replayWindowSeconds":300}}`

func TestV1EndpointAndRootConfigurationValidation(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint string
		allowLoopback  bool
		wantError      bool
	}{
		{name: "https origin", endpoint: "https://host.example"},
		{name: "https origin slash", endpoint: "https://host.example/"},
		{name: "loopback requires opt in", endpoint: "http://127.0.0.1:8787", wantError: true},
		{name: "loopback opted in", endpoint: "http://127.0.0.1:8787", allowLoopback: true},
		{name: "non loopback http", endpoint: "http://host.example", allowLoopback: true, wantError: true},
		{name: "path", endpoint: "https://host.example/api", wantError: true},
		{name: "userinfo", endpoint: "https://user@host.example", wantError: true},
		{name: "query", endpoint: "https://host.example?x=1", wantError: true},
		{name: "fragment", endpoint: "https://host.example#part", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateV1Endpoint(tc.endpoint, tc.allowLoopback)
			if (err != nil) != tc.wantError {
				t.Fatalf("validateV1Endpoint(%q, %t) error = %v, wantError %t", tc.endpoint, tc.allowLoopback, err, tc.wantError)
			}
		})
	}
	for _, tc := range []struct {
		name, endpoint, root string
		wantError            bool
	}{
		{name: "same origin", endpoint: "https://host.example", root: "https://host.example/api"},
		{name: "different path on same origin", endpoint: "https://host.example", root: "https://host.example/custom/v1"},
		{name: "different origin", endpoint: "https://host.example", root: "https://other.example/api", wantError: true},
		{name: "trailing slash", endpoint: "https://host.example", root: "https://host.example/api/", wantError: true},
		{name: "query", endpoint: "https://host.example", root: "https://host.example/api?x=1", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateV1HostAPIRoot(tc.endpoint, tc.root, false)
			if (err != nil) != tc.wantError {
				t.Fatalf("validateV1HostAPIRoot(%q, %q) error = %v, wantError %t", tc.endpoint, tc.root, err, tc.wantError)
			}
		})
	}
}

func TestV1ConfigureRejectsUnexpectedDiscoveryAPIVersion(t *testing.T) {
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/.well-known/takoform" {
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
		return v1HTTPResponse(http.StatusOK, strings.Replace(v1TestDiscovery, `"takoform.com/v1"`, `"takoform.com/v2"`, 1)), nil
	})}
	response := v1ConfigureForTest(t, client, map[string]tftypes.Value{
		"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
	})
	if !response.Diagnostics.HasError() || response.ResourceData != nil {
		t.Fatalf("unexpected discovery API was configured: diagnostics=%v data=%T", response.Diagnostics, response.ResourceData)
	}
}

func TestV1ConfigureRejectsConflictingOrInvalidTokenSourcesBeforeDiscovery(t *testing.T) {
	var requests int
	client := &http.Client{Transport: v1RoundTripFunc(func(*http.Request) (*http.Response, error) {
		requests++
		return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
	})}
	for _, tc := range []struct {
		name   string
		values map[string]tftypes.Value
	}{
		{name: "both token sources", values: map[string]tftypes.Value{
			"endpoint":   tftypes.NewValue(tftypes.String, "https://host.example"),
			"token":      tftypes.NewValue(tftypes.String, "configured-token"),
			"token_file": tftypes.NewValue(tftypes.String, "/does/not/exist"),
		}},
		{name: "missing token file", values: map[string]tftypes.Value{
			"endpoint":   tftypes.NewValue(tftypes.String, "https://host.example"),
			"token_file": tftypes.NewValue(tftypes.String, "/does/not/exist"),
		}},
		{name: "invalid insecure endpoint", values: map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "http://host.example"),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := v1ConfigureForTest(t, client, tc.values)
			if !response.Diagnostics.HasError() || response.ResourceData != nil {
				t.Fatalf("invalid configuration was accepted: %#v", response.Diagnostics)
			}
		})
	}
	if requests != 0 {
		t.Fatalf("invalid token/endpoint configuration made %d discovery requests", requests)
	}
}

func TestV1ConfigureChecksDiscoveredRootAndReadsTokenFile(t *testing.T) {
	t.Run("discovery root mismatch", func(t *testing.T) {
		var requests int
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			requests++
			if req.Method != http.MethodGet || req.URL.Path != "/.well-known/takoform" {
				t.Fatalf("unexpected discovery request: %s %s", req.Method, req.URL)
			}
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		})}
		response := v1ConfigureForTest(t, client, map[string]tftypes.Value{
			"endpoint":      tftypes.NewValue(tftypes.String, "https://host.example"),
			"host_api_root": tftypes.NewValue(tftypes.String, "https://host.example/other"),
		})
		if !response.Diagnostics.HasError() || response.ResourceData != nil || requests != 1 {
			t.Fatalf("mismatched discovery root result: diagnostics=%v data=%T requests=%d", response.Diagnostics, response.ResourceData, requests)
		}
	})

	t.Run("private token file rotates per request", func(t *testing.T) {
		dir := t.TempDir()
		tokenPath := filepath.Join(dir, "token")
		if err := os.WriteFile(tokenPath, []byte("file-token-v1"), 0o600); err != nil {
			t.Fatal(err)
		}
		var paths, authHeaders []string
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			paths = append(paths, req.URL.Path)
			if req.URL.Path == "/.well-known/takoform" {
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			}
			if req.URL.Path == "/api/me" {
				authHeaders = append(authHeaders, req.Header.Get("Authorization"))
				return v1HTTPResponse(http.StatusOK, `{"principal":"principal-1","label":null,"actor":null,"sessionId":null}`), nil
			}
			return v1HTTPResponse(http.StatusNotFound, `{}`), nil
		})}
		response := v1ConfigureForTest(t, client, map[string]tftypes.Value{
			"endpoint":   tftypes.NewValue(tftypes.String, "https://host.example"),
			"token_file": tftypes.NewValue(tftypes.String, tokenPath),
		})
		if response.Diagnostics.HasError() || response.ResourceData == nil {
			t.Fatalf("secure token-file config failed: %v", response.Diagnostics)
		}
		data := response.ResourceData.(*v1ProviderData)
		if _, err := data.client.Me(context.Background()); err != nil {
			t.Fatalf("first authenticated request with token-file value: %v", err)
		}
		// Atomically rotate the token file via rename.
		nextPath := filepath.Join(dir, "token.next")
		if err := os.WriteFile(nextPath, []byte("file-token-v2"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(nextPath, tokenPath); err != nil {
			t.Fatal(err)
		}
		if _, err := data.client.Me(context.Background()); err != nil {
			t.Fatalf("second authenticated request after token-file rotation: %v", err)
		}
		if strings.Join(paths, ",") != "/.well-known/takoform,/api/me,/api/me" {
			t.Fatalf("request paths = %v", paths)
		}
		if strings.Join(authHeaders, ",") != "Bearer file-token-v1,Bearer file-token-v2" {
			t.Fatalf("auth headers = %v, want rotated tokens", authHeaders)
		}
	})
}

func TestV1CreatePollReadRefreshNoOpUpdateAndDelete(t *testing.T) {
	const (
		resourceUID = "resource-1"
		operationID = "operation-1"
		createdAt   = "2026-12-04T10:00:00Z"
	)
	var calls []string
	var sawRefresh bool
	transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.Method+" "+req.URL.Path)
		switch {
		case req.URL.Path == "/.well-known/takoform":
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case req.Method == http.MethodGet && req.URL.Path == "/api/forms":
			if req.URL.Query().Get("form") != edgev1.EdgeKVNamespaceURL {
				t.Errorf("form support query = %q", req.URL.RawQuery)
			}
			body := `{"items":[{"form":"` + edgev1.EdgeKVNamespaceURL + `","update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`
			return v1HTTPResponse(http.StatusOK, body), nil
		case req.Method == http.MethodPost && req.URL.Path == "/api/resources":
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), `"form":"`+edgev1.EdgeKVNamespaceURL+`"`) ||
				!strings.Contains(string(body), `"name":"example-kv"`) || strings.Contains(string(body), `"space":`) {
				t.Errorf("unexpected create body: %s", body)
			}
			return v1HTTPResponse(http.StatusAccepted, `{"id":"`+operationID+`","resourceUid":"`+resourceUID+`","action":"create","generation":1,"status":"pending","reconciling":true,"effect":"unknown","createdAt":"`+createdAt+`","updatedAt":"`+createdAt+`"}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/api/operations/"+operationID:
			return v1HTTPResponse(http.StatusOK, `{"id":"`+operationID+`","resourceUid":"`+resourceUID+`","action":"create","generation":1,"status":"succeeded","reconciling":false,"effect":"complete","createdAt":"`+createdAt+`","updatedAt":"`+createdAt+`"}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/api/resources/"+resourceUID:
			if req.URL.Query().Get("refresh") == "true" {
				sawRefresh = true
			}
			return v1HTTPResponse(http.StatusOK, `{"uid":"`+resourceUID+`","form":"`+edgev1.EdgeKVNamespaceURL+`","name":"example-kv","clientReference":"ref-1","generation":1,"confirmed":{"generation":1,"spec":{}},"observedAt":"`+createdAt+`","phase":"idle","spec":{},"observed":{},"output":{},"lastOperation":"`+operationID+`","lastError":null,"createdAt":"`+createdAt+`"}`), nil
		case req.Method == http.MethodPut && req.URL.Path == "/api/resources/"+resourceUID:
			if got := req.Header.Get("Expected-Generation"); got != "1" {
				t.Errorf("no-op update expected generation header = %q, want 1", got)
			}
			return v1HTTPResponse(http.StatusNoContent, ""), nil
		case req.Method == http.MethodDelete && req.URL.Path == "/api/resources/"+resourceUID:
			if got := req.Header.Get("Expected-Generation"); got != "1" {
				t.Errorf("delete expected generation header = %q, want 1", got)
			}
			return v1HTTPResponse(http.StatusAccepted, `{"id":"delete-op","resourceUid":"`+resourceUID+`","action":"delete","generation":2,"status":"pending","reconciling":true,"effect":"unknown","createdAt":"`+createdAt+`","updatedAt":"`+createdAt+`"}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/api/operations/delete-op":
			return v1HTTPResponse(http.StatusOK, `{"id":"delete-op","resourceUid":"`+resourceUID+`","action":"delete","generation":2,"status":"succeeded","reconciling":false,"effect":"complete","createdAt":"`+createdAt+`","updatedAt":"`+createdAt+`"}`), nil
		default:
			t.Errorf("unexpected request %s %s?%s", req.Method, req.URL.Path, req.URL.RawQuery)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})
	data := v1ConfiguredDataForTest(t, &http.Client{Transport: transport})
	resource, schemaResponse := v1ResourceForTest(t, data, edgev1.EdgeKVNamespaceURL)
	ctx := context.Background()
	plan := v1PlanWithReferenceForTest(t, schemaResponse, "example-kv", "ref-1")
	var create frameworkresource.CreateResponse
	resource.Create(ctx, frameworkresource.CreateRequest{Plan: plan}, &create)
	if create.Diagnostics.HasError() {
		t.Fatalf("create/poll: %v", create.Diagnostics)
	}
	if got := len(calls); got != 5 {
		t.Fatalf("create/poll request count = %d, want discovery + support + create + poll + exact UID read; requests=%v", got, calls)
	}
	var gotID types.String
	if diags := create.State.GetAttribute(ctx, path.Root("id"), &gotID); diags.HasError() || gotID.ValueString() != resourceUID {
		t.Fatalf("created state id = %q (%v)", gotID.ValueString(), diags)
	}

	var read frameworkresource.ReadResponse
	read.State = create.State
	resource.Read(ctx, frameworkresource.ReadRequest{State: create.State}, &read)
	if read.Diagnostics.HasError() {
		t.Fatalf("refresh read: %v", read.Diagnostics)
	}
	if calls[len(calls)-1] != "GET /api/resources/"+resourceUID {
		t.Fatalf("read did not finish with exact UID GET: %v", calls)
	}
	if !sawRefresh {
		t.Fatalf("Read did not request ?refresh=true: %v", calls)
	}

	updatePlan := v1PlanWithReferenceForTest(t, schemaResponse, "example-kv", "ref-1")
	var update frameworkresource.UpdateResponse
	update.State = read.State
	updateStart := len(calls)
	resource.Update(ctx, frameworkresource.UpdateRequest{State: read.State, Plan: updatePlan}, &update)
	if update.Diagnostics.HasError() {
		t.Fatalf("204 no-op update: %v", update.Diagnostics)
	}
	updateCalls := calls[updateStart:]
	if strings.Join(updateCalls, ",") != "PUT /api/resources/"+resourceUID+",GET /api/resources/"+resourceUID {
		t.Fatalf("204 no-op update requests = %v, want PUT then exact UID read and no poll", updateCalls)
	}

	var deleted frameworkresource.DeleteResponse
	deleted.State = update.State
	resource.Delete(ctx, frameworkresource.DeleteRequest{State: update.State}, &deleted)
	if deleted.Diagnostics.HasError() || !deleted.State.Raw.IsNull() {
		t.Fatalf("delete did not clear state: diagnostics=%v state-null=%t", deleted.Diagnostics, deleted.State.Raw.IsNull())
	}
	if got := calls[len(calls)-1]; got != "GET /api/operations/delete-op" {
		t.Fatalf("delete request = %q, calls=%v", got, calls)
	}
}

func TestV1ReadAndDeleteOnlyTreatTyped404AsNotFound(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		content    string
		wantRemove bool
	}{
		{name: "typed not found", status: http.StatusNotFound, body: `{"type":"https://takoform.com/v1/problems/not-found","title":"Not found","status":404}`, content: "application/problem+json", wantRemove: true},
		{name: "bare 404", status: http.StatusNotFound, body: `{"message":"not found"}`, content: "application/json"},
		{name: "HTML 404", status: http.StatusNotFound, body: `<html>not found</html>`, content: "text/html"},
		{name: "malformed 404", status: http.StatusNotFound, body: `{`, content: "application/json"},
		{name: "unknown problem 404", status: http.StatusNotFound, body: `{"type":"https://takoform.com/v1/problems/other","title":"Other","status":404}`, content: "application/problem+json"},
		{name: "503 host unavailable", status: http.StatusServiceUnavailable, body: `{"type":"https://takoform.com/v1/problems/temporarily-unavailable","title":"Unavailable","status":503}`, content: "application/problem+json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/.well-known/takoform" {
					return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
				}
				if (req.Method == http.MethodGet || req.Method == http.MethodDelete) && req.URL.Path == "/api/resources/uid-read" {
					if req.Method == http.MethodGet && req.URL.Query().Get("refresh") != "true" {
						t.Errorf("Read did not request refresh=true: %s", req.URL)
					}
					response := v1HTTPResponse(tc.status, tc.body)
					response.Header.Set("Content-Type", tc.content)
					return response, nil
				}
				t.Errorf("unexpected request %s %s", req.Method, req.URL)
				return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
			})
			data := v1ConfiguredDataForTest(t, &http.Client{Transport: transport})
			resource, schemaResponse := v1ResourceForTest(t, data, edgev1.EdgeKVNamespaceURL)
			state := tfsdk.State{Schema: schemaResponse.Schema, Raw: v1RawResource(t, schemaResponse, nil)}
			var stateDiags diag.Diagnostics
			v1WriteResource(context.Background(), &state, resource.def, hostv1.Resource{
				UID: "uid-read", Form: edgev1.EdgeKVNamespaceURL, Name: "read-target", Generation: 4,
				Phase: "idle", Spec: map[string]any{}, Observed: map[string]any{}, Output: map[string]any{},
				LastOperation: "op-read", CreatedAt: "2026-12-04T10:00:00Z",
			}, &stateDiags)
			if stateDiags.HasError() {
				t.Fatalf("prepare prior state: %v", stateDiags)
			}
			var response frameworkresource.ReadResponse
			response.State = state
			resource.Read(context.Background(), frameworkresource.ReadRequest{State: state}, &response)
			if response.State.Raw.IsNull() != tc.wantRemove {
				t.Fatalf("state removed=%t, want %t; diagnostics=%v", response.State.Raw.IsNull(), tc.wantRemove, response.Diagnostics)
			}
			if !tc.wantRemove && (!response.Diagnostics.HasError() || !response.State.Raw.Equal(state.Raw)) {
				t.Fatalf("503 should diagnose and preserve exact state: diagnostics=%v equal=%t", response.Diagnostics, response.State.Raw.Equal(state.Raw))
			}
			if tc.wantRemove && response.Diagnostics.HasError() {
				t.Fatalf("404 should remove state without error: %v", response.Diagnostics)
			}

			var deleted frameworkresource.DeleteResponse
			deleted.State = state
			resource.Delete(context.Background(), frameworkresource.DeleteRequest{State: state}, &deleted)
			if deleted.State.Raw.IsNull() != tc.wantRemove {
				t.Fatalf("Delete removed state=%t, want %t; diagnostics=%v", deleted.State.Raw.IsNull(), tc.wantRemove, deleted.Diagnostics)
			}
			if tc.wantRemove && deleted.Diagnostics.HasError() {
				t.Fatalf("typed 404 should make Delete idempotently clear state: %v", deleted.Diagnostics)
			}
			if !tc.wantRemove && (!deleted.Diagnostics.HasError() || !deleted.State.Raw.Equal(state.Raw)) {
				t.Fatalf("untyped 404/503 should diagnose and preserve exact state: diagnostics=%v equal=%t", deleted.Diagnostics, deleted.State.Raw.Equal(state.Raw))
			}
		})
	}
}

func TestV1ImportWrongFormFailsClosed(t *testing.T) {
	const wrongForm = "https://edge.forms.takoform.com/forms/ModuleWorker/1.0.0/"
	transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/.well-known/takoform" {
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		}
		if req.Method == http.MethodGet && req.URL.Path == "/api/resources/imported-uid" {
			return v1HTTPResponse(http.StatusOK, `{"uid":"imported-uid","form":"`+wrongForm+`","name":"other","clientReference":null,"generation":1,"confirmed":{"generation":1,"spec":{}},"observedAt":"2026-12-04T10:00:00Z","phase":"idle","spec":{},"observed":{},"output":{},"lastOperation":"op-1","lastError":null,"createdAt":"2026-12-04T10:00:00Z"}`), nil
		}
		t.Errorf("unexpected request %s %s", req.Method, req.URL)
		return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
	})
	data := v1ConfiguredDataForTest(t, &http.Client{Transport: transport})
	resource, schemaResponse := v1ResourceForTest(t, data, edgev1.EdgeKVNamespaceURL)
	ctx := context.Background()
	imported := frameworkresource.ImportStateResponse{State: tfsdk.State{Schema: schemaResponse.Schema, Raw: v1RawResource(t, schemaResponse, nil)}}
	resource.ImportState(ctx, frameworkresource.ImportStateRequest{ID: "imported-uid"}, &imported)
	if imported.Diagnostics.HasError() {
		t.Fatalf("import exact UID: %v", imported.Diagnostics)
	}
	before := imported.State.Raw.Copy()
	var read frameworkresource.ReadResponse
	read.State = imported.State
	resource.Read(ctx, frameworkresource.ReadRequest{State: imported.State}, &read)
	if !read.Diagnostics.HasError() || !read.State.Raw.Equal(before) {
		t.Fatalf("wrong-Form import did not fail closed: diagnostics=%v unchanged=%t", read.Diagnostics, read.State.Raw.Equal(before))
	}
}

func TestV1PartialCreatePreservesAcknowledgedUIDAndError(t *testing.T) {
	const (
		uid     = "created-but-unreadable"
		opID    = "accepted-create"
		created = "2026-12-04T10:00:00Z"
	)
	transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch {
		case req.URL.Path == "/.well-known/takoform":
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case req.Method == http.MethodGet && req.URL.Path == "/api/forms":
			return v1HTTPResponse(http.StatusOK, `{"items":[{"form":"`+edgev1.EdgeKVNamespaceURL+`","update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`), nil
		case req.Method == http.MethodGet && (req.URL.Path == "/api/resources" || req.URL.Path == "/api/operations"):
			return v1HTTPResponse(http.StatusOK, `{"items":[],"nextCursor":null}`), nil
		case req.Method == http.MethodPost && req.URL.Path == "/api/resources":
			return v1HTTPResponse(http.StatusAccepted, `{"id":"`+opID+`","resourceUid":"`+uid+`","action":"create","generation":1,"status":"pending","reconciling":true,"effect":"unknown","createdAt":"`+created+`","updatedAt":"`+created+`"}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/api/operations/"+opID:
			return v1HTTPResponse(http.StatusOK, `{"id":"`+opID+`","resourceUid":"`+uid+`","action":"create","generation":1,"status":"succeeded","reconciling":false,"effect":"complete","createdAt":"`+created+`","updatedAt":"`+created+`"}`), nil
		case req.Method == http.MethodGet && req.URL.Path == "/api/resources/"+uid:
			return v1HTTPResponse(http.StatusServiceUnavailable, `{"type":"https://takoform.com/v1/problems/temporarily-unavailable","title":"Read unavailable","status":503}`), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})
	data := v1ConfiguredDataForTest(t, &http.Client{Transport: transport})
	resource, schemaResponse := v1ResourceForTest(t, data, edgev1.EdgeKVNamespaceURL)
	plan := v1PlanWithReferenceForTest(t, schemaResponse, "partial-create", "ref-partial")
	var response frameworkresource.CreateResponse
	resource.Create(context.Background(), frameworkresource.CreateRequest{Plan: plan}, &response)
	if !response.Diagnostics.HasError() {
		t.Fatal("create whose accepted UID could not be read returned no diagnostic")
	}
	var gotID types.String
	if diags := response.State.GetAttribute(context.Background(), path.Root("id"), &gotID); diags.HasError() || gotID.ValueString() != uid {
		t.Fatalf("partial create lost acknowledged UID: id=%q diagnostics=%v state=%v", gotID.ValueString(), diags, response.State.Raw)
	}
}

func TestV1SettlementUsesProviderAllowanceAndOmitsAllowanceForFreeOffering(t *testing.T) {
	for _, tc := range []struct {
		name, pricing string
		wantAllowance bool
	}{
		{name: "paid uses provider default", pricing: "metered", wantAllowance: true},
		{name: "free omits allowance", pricing: "free", wantAllowance: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settlement := `{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://docs.example/terms","reconcileLimitSeconds":600,"usageDelayLimitSeconds":60,"paymentMethods":[{"method":"https://payments.example/checkout","asset":"USD","billingModel":"prepaid","minAmount":"0","maxAmount":"999999999999999999.99999999","supportsStanding":true,"maxWindowSeconds":null,"supportsTopUp":true,"refundPolicy":"full","autonomous":false}]}`
			discovery := strings.TrimSuffix(v1TestDiscovery, "}") + `,"settlement":` + settlement + "}"
			offering := `{"id":"basic","revision":"r1","form":"` + edgev1.EdgeKVNamespaceURL + `","pricing":"` + tc.pricing + `","asset":"USD","taxMode":"exclusive","billingPrecision":8,"components":[],"exitGraceSeconds":86400,"acceptedMethods":[],"termsUrl":"https://docs.example/terms"}`
			transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/.well-known/takoform":
					return v1HTTPResponse(http.StatusOK, discovery), nil
				case "/api/offerings":
					if req.URL.Query().Get("form") != edgev1.EdgeKVNamespaceURL {
						t.Errorf("offering lookup did not use exact Form URL: %s", req.URL)
					}
					return v1HTTPResponse(http.StatusOK, `{"items":[`+offering+`],"nextCursor":null}`), nil
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL)
					return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
				}
			})
			response := v1ConfigureForTest(t, &http.Client{Transport: transport}, map[string]tftypes.Value{
				"endpoint":                tftypes.NewValue(tftypes.String, "https://host.example"),
				"settlement_allowance_id": tftypes.NewValue(tftypes.String, "allowance-default"),
			})
			if response.Diagnostics.HasError() || response.ResourceData == nil {
				t.Fatalf("configure settlement provider: %v", response.Diagnostics)
			}
			resource, _ := v1ResourceForTest(t, response.ResourceData.(*v1ProviderData), edgev1.EdgeKVNamespaceURL)
			resolved, err := resource.resolveSettlement(context.Background(), v1BillingBinding{}, v1BillingBinding{})
			if err != nil {
				t.Fatalf("resolve default Offering: %v", err)
			}
			if resolved == nil || resolved.Offering.ID != "basic" || resolved.Offering.Revision != "r1" {
				t.Fatalf("resolved Offering = %#v", resolved)
			}
			if (resolved.AllowanceID != nil) != tc.wantAllowance {
				t.Fatalf("AllowanceID = %#v, want present=%t", resolved.AllowanceID, tc.wantAllowance)
			}
			if tc.wantAllowance && *resolved.AllowanceID != "allowance-default" {
				t.Fatalf("provider default AllowanceID = %q", *resolved.AllowanceID)
			}
		})
	}
}

func TestV1WorkerVersionAndContainerRuntimeInputsNeverEnterState(t *testing.T) {
	const secret = "private-value-must-not-enter-state"
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		form string
		spec map[string]any
	}{
		{
			name: "WorkerVersion",
			form: edgev1.WorkerVersionURL,
			spec: map[string]any{
				"worker":   map[string]any{"resourceUid": "worker-1"},
				"bundle":   map[string]any{"resourceUid": "bundle-1"},
				"handlers": []any{"fetch"}, "requiredSensitiveVars": []any{"API_KEY"},
			},
		},
		{
			name: "Container",
			form: edgev1.ContainerURL,
			spec: map[string]any{
				"image":    "docker.io/library/nginx:1@sha256:" + strings.Repeat("a", 64),
				"httpPort": 8080, "healthPath": "/health", "workloadRevision": "rev-1",
				"requiredSensitiveVars": []any{"API_KEY"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource := &v1Resource{def: v1FormByURLForTest(t, tc.form), data: &v1ProviderData{
				runtimeInputNonce: "nonce-create", runtimeInputs: map[string]string{"API_KEY": secret},
				discovery: hostv1.Discovery{PrivateInputs: true},
			}}
			schemaResponse := v1SchemaForTest(t, resource)
			typedSpec, err := v1StateSpec(ctx, resource.def, tc.spec)
			if err != nil {
				t.Fatalf("make typed desired spec: %v", err)
			}
			plan := v1PlanForTest(t, schemaResponse, "private-input-resource")
			if diags := plan.SetAttribute(ctx, path.Root("spec"), typedSpec); diags.HasError() {
				t.Fatal(diags)
			}
			inputs, err := resource.privateInputs(ctx, plan, tc.spec, nil, "", true)
			if err != nil || inputs == nil || (*inputs)["API_KEY"] != secret {
				t.Fatalf("create runtime input = %#v, %v", inputs, err)
			}
			// Apply-only values arrive from provider configuration and are sent to
			// the Host, while the resource state stores only public desired input.
			state := tfsdk.State{Schema: schemaResponse.Schema, Raw: v1RawResource(t, schemaResponse, nil)}
			var writeDiags diag.Diagnostics
			v1WriteResource(ctx, &state, resource.def, hostv1.Resource{
				UID: "private-resource", Form: tc.form, Name: "private-input-resource", Generation: 1,
				Phase: "idle", Spec: tc.spec, Observed: map[string]any{}, Output: map[string]any{},
				LastOperation: "private-op", CreatedAt: "2026-12-04T10:00:00Z",
			}, &writeDiags)
			if writeDiags.HasError() {
				t.Fatalf("write public state: %v", writeDiags)
			}
			if strings.Contains(state.Raw.String(), secret) {
				t.Fatal("private runtime input value appeared in Terraform resource state")
			}

			resource.data.runtimeInputNonce = "nonce-update"
			resource.data.runtimeInputs = map[string]string{"API_KEY": "rotated-private-value"}
			updated, err := resource.privateInputs(ctx, plan, tc.spec, tc.spec, "nonce-create", false)
			if err != nil || updated == nil || (*updated)["API_KEY"] != "rotated-private-value" {
				t.Fatalf("update runtime input = %#v, %v", updated, err)
			}
			if strings.Contains(state.Raw.String(), "rotated-private-value") {
				t.Fatal("rotated runtime input value appeared in Terraform resource state")
			}
		})
	}
}

func v1FormByURLForTest(t *testing.T, formURL string) v1FormDef {
	t.Helper()
	for _, def := range v1Forms {
		if def.form == formURL {
			return def
		}
	}
	t.Fatalf("no v1 Form definition for %q", formURL)
	return v1FormDef{}
}

func v1ProviderRawConfig(t *testing.T, schema providerschema.Schema, values map[string]tftypes.Value) tftypes.Value {
	t.Helper()
	object, ok := schema.Type().TerraformType(context.Background()).(tftypes.Object)
	if !ok {
		t.Fatal("provider schema type is not an object")
	}
	for name, typ := range object.AttributeTypes {
		if _, supplied := values[name]; !supplied {
			values[name] = tftypes.NewValue(typ, nil)
		}
	}
	return tftypes.NewValue(object, values)
}

func v1RawResource(t *testing.T, schema frameworkresource.SchemaResponse, supplied map[string]tftypes.Value) tftypes.Value {
	t.Helper()
	if supplied == nil {
		supplied = map[string]tftypes.Value{}
	}
	object, ok := schema.Schema.Type().TerraformType(context.Background()).(tftypes.Object)
	if !ok {
		t.Fatal("resource schema type is not an object")
	}
	for name, typ := range object.AttributeTypes {
		if _, exists := supplied[name]; !exists {
			supplied[name] = tftypes.NewValue(typ, nil)
		}
	}
	return tftypes.NewValue(object, supplied)
}

func v1PlanForTest(t *testing.T, schemaResponse frameworkresource.SchemaResponse, name string) tfsdk.Plan {
	t.Helper()
	return tfsdk.Plan{Schema: schemaResponse.Schema, Raw: v1RawResource(t, schemaResponse, map[string]tftypes.Value{
		"name": tftypes.NewValue(tftypes.String, name),
	})}
}

func v1PlanWithReferenceForTest(t *testing.T, schemaResponse frameworkresource.SchemaResponse, name, reference string) tfsdk.Plan {
	t.Helper()
	return tfsdk.Plan{Schema: schemaResponse.Schema, Raw: v1RawResource(t, schemaResponse, map[string]tftypes.Value{
		"name":             tftypes.NewValue(tftypes.String, name),
		"client_reference": tftypes.NewValue(tftypes.String, reference),
	})}
}

func v1ResourceForTest(t *testing.T, data *v1ProviderData, formURL string) (*v1Resource, frameworkresource.SchemaResponse) {
	t.Helper()
	for _, factory := range newV1Resources() {
		candidate, ok := factory().(*v1Resource)
		if !ok || candidate.def.form != formURL {
			continue
		}
		var configured frameworkresource.ConfigureResponse
		candidate.Configure(context.Background(), frameworkresource.ConfigureRequest{ProviderData: data}, &configured)
		if configured.Diagnostics.HasError() {
			t.Fatalf("configure %s: %v", formURL, configured.Diagnostics)
		}
		return candidate, v1SchemaForTest(t, candidate)
	}
	t.Fatalf("no v1 resource for exact Form %q", formURL)
	return nil, frameworkresource.SchemaResponse{}
}

func v1ConfiguredDataForTest(t *testing.T, httpClient *http.Client) *v1ProviderData {
	t.Helper()
	response := v1ConfigureForTest(t, httpClient, map[string]tftypes.Value{
		"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
	})
	if response.Diagnostics.HasError() || response.ResourceData == nil {
		t.Fatalf("configure v1 provider: %v", response.Diagnostics)
	}
	return response.ResourceData.(*v1ProviderData)
}

func v1ConfigureForTest(t *testing.T, httpClient *http.Client, values map[string]tftypes.Value) frameworkprovider.ConfigureResponse {
	t.Helper()
	candidate := NewV1WithHTTPClient("test", httpClient)()
	schemaResponse := v1ProviderSchemaForTest(t, candidate)
	var response frameworkprovider.ConfigureResponse
	candidate.Configure(context.Background(), frameworkprovider.ConfigureRequest{Config: tfsdk.Config{
		Schema: schemaResponse.Schema,
		Raw:    v1ProviderRawConfig(t, schemaResponse.Schema, values),
	}}, &response)
	return response
}

func TestV1AddressFormsExposeHostnameAndValidateExactHTTPSURL(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name    string
		form    string
		urlAttr string
		spec    map[string]any
	}{
		{
			name:    "WorkerEndpoint",
			form:    edgev1.WorkerEndpointURL,
			urlAttr: "url",
			spec:    map[string]any{"worker": map[string]any{"resourceUid": "worker-1"}},
		},
		{
			name:    "WorkerCustomDomain",
			form:    edgev1.WorkerCustomDomainURL,
			urlAttr: "url",
			spec:    map[string]any{"worker": map[string]any{"resourceUid": "worker-1"}, "hostname": "app.example.net"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &v1Resource{def: v1FormByURLForTest(t, tc.form)}
			schemaResp := v1SchemaForTest(t, r)
			if _, ok := schemaResp.Schema.Attributes["hostname"].(resourceschema.StringAttribute); !ok {
				t.Fatalf("%s schema missing computed hostname attribute", tc.name)
			}
			if _, ok := schemaResp.Schema.Attributes[tc.urlAttr].(resourceschema.StringAttribute); !ok {
				t.Fatalf("%s schema missing computed %s attribute", tc.name, tc.urlAttr)
			}
			if _, deprecated := schemaResp.Schema.Attributes["endpoint_url"]; deprecated {
				t.Fatalf("%s schema must expose unified url attribute, not endpoint_url", tc.name)
			}

			state := tfsdk.State{Schema: schemaResp.Schema, Raw: v1RawResource(t, schemaResp, nil)}
			validRecord := hostv1.Resource{
				UID: "addr-1", Form: tc.form, Name: "addr", Generation: 1, Phase: "idle",
				Spec: tc.spec, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: tc.spec},
				Observed: map[string]any{}, Output: map[string]any{"hostname": "app.example.net", "url": "https://app.example.net/"},
				LastOperation: "op-1", CreatedAt: "2026-12-04T10:00:00Z",
			}
			var diags diag.Diagnostics
			v1WriteResource(ctx, &state, r.def, validRecord, &diags)
			if diags.HasError() {
				t.Fatalf("valid address output rejected: %v", diags)
			}
			if got := v1StringValue(ctx, state, "hostname", &diags).ValueString(); got != "app.example.net" {
				t.Fatalf("hostname = %q, want app.example.net", got)
			}
			if got := v1StringValue(ctx, state, tc.urlAttr, &diags).ValueString(); got != "https://app.example.net/" {
				t.Fatalf("%s = %q, want https://app.example.net/", tc.urlAttr, got)
			}

			for _, bad := range []struct {
				label  string
				output map[string]any
			}{
				{"mismatched url host", map[string]any{"hostname": "app.example.net", "url": "https://other.example.net/"}},
				{"missing trailing slash", map[string]any{"hostname": "app.example.net", "url": "https://app.example.net"}},
				{"extra path", map[string]any{"hostname": "app.example.net", "url": "https://app.example.net/v1"}},
				{"missing hostname", map[string]any{"url": "https://app.example.net/"}},
				{"missing url", map[string]any{"hostname": "app.example.net"}},
				{"non-canonical hostname", map[string]any{"hostname": "APP.example.net", "url": "https://APP.example.net/"}},
				{"credentials in url", map[string]any{"hostname": "app.example.net", "url": "https://secret@app.example.net/"}},
			} {
				t.Run(bad.label, func(t *testing.T) {
					rec := validRecord
					rec.Output = bad.output
					copyState := state
					var badDiags diag.Diagnostics
					v1WriteResource(ctx, &copyState, r.def, rec, &badDiags)
					if !badDiags.HasError() || !copyState.Raw.Equal(state.Raw) {
						t.Fatalf("invalid output %#v should fail closed without mutating state: diags=%v", bad.output, badDiags)
					}
					if strings.Contains(badDiags[0].Detail(), "secret") {
						t.Fatalf("diagnostic leaked credentials: %v", badDiags)
					}
				})
			}
		})
	}
}

func TestV1HostErrorSurfacesOperationID(t *testing.T) {
	var diags diag.Diagnostics
	v1HostError(&diags, "Busy", &hostv1.ProblemError{
		StatusCode:  http.StatusConflict,
		Type:        hostv1.ProblemResourceBusy,
		OperationID: "op-blocking-42",
	})
	if len(diags) != 1 {
		t.Fatalf("got %d diagnostics, want 1", len(diags))
	}
	detail := diags[0].Detail()
	if !strings.Contains(detail, string(hostv1.ProblemResourceBusy)) || !strings.Contains(detail, "op-blocking-42") {
		t.Fatalf("v1HostError detail = %q, want problem type and operationId", detail)
	}
}

func assertV1ResourceAttributeDescriptions(t *testing.T, prefix string, attrs map[string]resourceschema.Attribute) {
	t.Helper()
	for name, attribute := range attrs {
		attrPath := prefix + "." + name
		if strings.TrimSpace(attribute.GetDescription()) == "" {
			t.Errorf("%s has an empty Description", attrPath)
		}
		switch nested := attribute.(type) {
		case resourceschema.SingleNestedAttribute:
			assertV1ResourceAttributeDescriptions(t, attrPath, nested.Attributes)
		case resourceschema.SetNestedAttribute:
			assertV1ResourceAttributeDescriptions(t, attrPath+"[]", nested.NestedObject.Attributes)
		case resourceschema.ListNestedAttribute:
			assertV1ResourceAttributeDescriptions(t, attrPath+"[]", nested.NestedObject.Attributes)
		case resourceschema.MapNestedAttribute:
			assertV1ResourceAttributeDescriptions(t, attrPath+"[*]", nested.NestedObject.Attributes)
		}
	}
}

func TestV1SchemasHaveNonEmptyDescriptions(t *testing.T) {
	p := NewV1("5.0.0")()
	providerSchema := v1ProviderSchemaForTest(t, p)
	if strings.TrimSpace(providerSchema.Schema.Description) == "" {
		t.Error("provider schema has an empty Description")
	}
	if len(providerSchema.Schema.Attributes) == 0 {
		t.Fatal("provider schema has no attributes")
	}
	for name, attribute := range providerSchema.Schema.Attributes {
		if strings.TrimSpace(attribute.GetDescription()) == "" {
			t.Errorf("provider.%s has an empty Description", name)
		}
		switch nested := attribute.(type) {
		case providerschema.SingleNestedAttribute:
			for childName, child := range nested.Attributes {
				if strings.TrimSpace(child.GetDescription()) == "" {
					t.Errorf("provider.%s.%s has an empty Description", name, childName)
				}
			}
		}
	}

	resources := p.Resources(context.Background())
	if len(resources) != 19 {
		t.Fatalf("v1 provider registers %d resources, want 19 (18 Edge Forms + takoform_resource)", len(resources))
	}
	for _, factory := range resources {
		res := factory()
		var meta frameworkresource.MetadataResponse
		res.Metadata(context.Background(), frameworkresource.MetadataRequest{ProviderTypeName: "takoform"}, &meta)
		schemaResp := v1SchemaForTest(t, res)
		if strings.TrimSpace(schemaResp.Schema.Description) == "" {
			t.Errorf("resource %s schema has an empty Description", meta.TypeName)
		}
		assertV1ResourceAttributeDescriptions(t, meta.TypeName, schemaResp.Schema.Attributes)
	}
}

func TestV1CreateNeverInjectsAllowanceForFreeOfferings(t *testing.T) {
	ctx := t.Context()
	settlement := `{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://docs.example/terms","reconcileLimitSeconds":600,"usageDelayLimitSeconds":60,"paymentMethods":[{"method":"https://payments.example/checkout","asset":"USD","billingModel":"prepaid","minAmount":"0","maxAmount":"999999999999999999.99999999","supportsStanding":true,"maxWindowSeconds":null,"supportsTopUp":true,"refundPolicy":"full","autonomous":false}]}`
	discovery := strings.TrimSuffix(v1TestDiscovery, "}") + `,"settlement":` + settlement + "}"

	for _, tc := range []struct {
		name   string
		form   string
		spec   map[string]any
		output map[string]any
	}{
		{
			name: "takoform_worker_bundle",
			form: edgev1.WorkerBundleURL,
			spec: map[string]any{"artifact": map[string]any{"url": "https://artifacts.example/bundle.tar.gz", "sha256": strings.Repeat("a", 64)}},
		},
		{
			name: "takoform_worker_version",
			form: edgev1.WorkerVersionURL,
			spec: map[string]any{
				"worker":   map[string]any{"resourceUid": "worker-1"},
				"bundle":   map[string]any{"resourceUid": "bundle-1"},
				"handlers": []any{"fetch"},
			},
		},
		{
			name: "takoform_worker_deployment",
			form: edgev1.WorkerDeploymentURL,
			spec: map[string]any{
				"worker": map[string]any{"resourceUid": "worker-1"},
				"versions": []any{
					map[string]any{"workerVersion": map[string]any{"resourceUid": "ver-1"}, "weight": 10000},
				},
			},
		},
		{
			name:   "takoform_worker_endpoint",
			form:   edgev1.WorkerEndpointURL,
			spec:   map[string]any{"worker": map[string]any{"resourceUid": "worker-1"}},
			output: map[string]any{"hostname": "api.workers.example", "url": "https://api.workers.example/"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			normalizedSpec, err := edgev1.NormalizeSpec(tc.form, tc.spec)
			if err != nil {
				t.Fatalf("normalize spec: %v", err)
			}
			var createCalls int
			offeringJSON := `{"id":"free-tier","revision":"r1","form":"` + tc.form + `","pricing":"free","asset":"USD","taxMode":"exclusive","billingPrecision":8,"components":[],"acceptedMethods":[],"exitGraceSeconds":86400,"termsUrl":"https://docs.example/terms"}`
			outputMap := tc.output
			if outputMap == nil {
				outputMap = map[string]any{}
			}
			record := hostv1.Resource{
				UID:           "res-free-1",
				Form:          tc.form,
				Name:          "free-example",
				Generation:    1,
				Phase:         "idle",
				Spec:          normalizedSpec,
				Confirmed:     &hostv1.ConfirmedState{Generation: 1, Spec: normalizedSpec},
				Observed:      map[string]any{},
				Output:        outputMap,
				LastOperation: "op-free-1",
				CreatedAt:     "2026-12-04T10:00:00Z",
				Billing:       &hostv1.ResourceBilling{Offering: hostv1.OfferingRef{ID: "free-tier", Revision: "r1"}, ExitGraceSeconds: 86400},
			}
			recordBytes, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			pendingOpBytes, err := json.Marshal(hostv1.Operation{
				ID:          "op-free-1",
				Action:      "create",
				ResourceUID: record.UID,
				Generation:  1,
				Status:      "pending",
				Reconciling: true,
				Effect:      "unknown",
				CreatedAt:   "2026-12-04T10:00:00Z",
				UpdatedAt:   "2026-12-04T10:00:00Z",
			})
			if err != nil {
				t.Fatal(err)
			}
			succeededOpBytes, err := json.Marshal(hostv1.Operation{
				ID:          "op-free-1",
				Action:      "create",
				ResourceUID: record.UID,
				Generation:  1,
				Status:      "succeeded",
				Effect:      "complete",
				CreatedAt:   "2026-12-04T10:00:00Z",
				UpdatedAt:   "2026-12-04T10:00:00Z",
			})
			if err != nil {
				t.Fatal(err)
			}

			transport := v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET " + hostv1.DiscoveryPath:
					return v1HTTPResponse(http.StatusOK, discovery), nil
				case "GET /api/forms":
					return v1HTTPResponse(http.StatusOK, `{"items":[{"form":"`+tc.form+`","update":false,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`), nil
				case "GET /api/offerings":
					return v1HTTPResponse(http.StatusOK, `{"items":[`+offeringJSON+`],"nextCursor":null}`), nil
				case "POST /api/resources":
					createCalls++
					var raw map[string]any
					if err := json.NewDecoder(req.Body).Decode(&raw); err != nil {
						t.Fatalf("decode create request: %v", err)
					}
					if ref, ok := raw["clientReference"].(string); ok {
						record.ClientReference = &ref
						recordBytes, err = json.Marshal(record)
						if err != nil {
							t.Fatal(err)
						}
					}
					settlementObj, ok := raw["settlement"].(map[string]any)
					if !ok {
						t.Fatalf("create request missing settlement object: %#v", raw)
					}
					if _, hasAllowance := settlementObj["allowanceId"]; hasAllowance {
						t.Fatalf("%s create injected allowanceId into free Offering settlement: %#v", tc.name, settlementObj)
					}
					return v1HTTPResponse(http.StatusAccepted, string(pendingOpBytes)), nil
				case "GET /api/operations/op-free-1":
					return v1HTTPResponse(http.StatusOK, string(succeededOpBytes)), nil
				case "GET /api/resources/res-free-1":
					return v1HTTPResponse(http.StatusOK, string(recordBytes)), nil
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL)
					return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
				}
			})

			configured := v1ConfigureForTest(t, &http.Client{Transport: transport}, map[string]tftypes.Value{
				"endpoint":                tftypes.NewValue(tftypes.String, "https://host.example"),
				"settlement_allowance_id": tftypes.NewValue(tftypes.String, "alw_provider_default"),
			})
			if configured.Diagnostics.HasError() || configured.ResourceData == nil {
				t.Fatalf("configure provider: %v", configured.Diagnostics)
			}
			r, schemaResp := v1ResourceForTest(t, configured.ResourceData.(*v1ProviderData), tc.form)
			typedSpec, err := v1StateSpec(ctx, r.def, normalizedSpec)
			if err != nil {
				t.Fatalf("build typed spec: %v", err)
			}
			plan := v1PlanForTest(t, schemaResp, "free-example")
			if diags := plan.SetAttribute(ctx, path.Root("spec"), typedSpec); diags.HasError() {
				t.Fatalf("set plan spec: %v", diags)
			}
			var createResp frameworkresource.CreateResponse
			r.Create(ctx, frameworkresource.CreateRequest{Plan: plan}, &createResp)
			if createResp.Diagnostics.HasError() {
				t.Fatalf("create %s with free Offering failed: %v", tc.name, createResp.Diagnostics)
			}
			if createCalls != 1 {
				t.Fatalf("createCalls = %d, want 1", createCalls)
			}
			var diags diag.Diagnostics
			gotAllowance := v1StringValue(ctx, createResp.State, "allowance_id", &diags)
			if diags.HasError() || !gotAllowance.IsNull() {
				t.Fatalf("allowance_id in state = %v (diags=%v), want null for free Offering", gotAllowance, diags)
			}
		})
	}
}
