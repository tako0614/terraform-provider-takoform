package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

func TestV1CreateDoesNotAdoptAcrossStates(t *testing.T) {
	const form = edgev1.ModuleWorkerURL
	var keys, references []string
	data := v1ConfiguredDataForTest(t, &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "GET /api/forms":
			return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`, form)), nil
		case "POST /api/resources":
			var input hostv1.CreateResourceRequest
			if err := json.NewDecoder(req.Body).Decode(&input); err != nil || input.ClientReference == nil {
				t.Fatalf("invalid Create request: %v", err)
			}
			keys = append(keys, req.Header.Get("Idempotency-Key"))
			references = append(references, *input.ClientReference)
			response := v1HTTPResponse(http.StatusConflict, `{"type":"https://takoform.com/v1/problems/name-conflict","title":"Name conflict","status":409}`)
			response.Header.Set("Content-Type", "application/problem+json")
			return response, nil
		default:
			t.Fatalf("attempted adoption request %s %s", req.Method, req.URL)
			return nil, nil
		}
	})})
	r, schema := v1ResourceForTest(t, data, form)
	plan := v1PlanForTest(t, schema, "shared-name")
	for range 2 {
		var result resource.CreateResponse
		r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &result)
		if !result.State.Raw.IsNull() || !result.Diagnostics.HasError() || !strings.Contains(result.Diagnostics.Errors()[0].Detail(), "terraform import") {
			t.Fatalf("name conflict must give import guidance without adopting state: %v", result.Diagnostics)
		}
	}
	if len(keys) != 2 || len(references) != 2 || keys[0] == keys[1] || references[0] == references[1] {
		t.Fatal("independent Create attempts reused a key or reference for the same form and name")
	}
}

func TestV1CreateSkipsRecoveryWhenReferenceOrPrivateInputsCannotBeVerified(t *testing.T) {
	for _, tc := range []struct {
		name, form, reference string
		privateInputs         map[string]string
		wantPost              bool
	}{
		{name: "caller-supplied reference", form: edgev1.ModuleWorkerURL, reference: "shared-ref", wantPost: true},
		{name: "private values in ambiguous request", form: edgev1.ContainerURL, privateInputs: map[string]string{"API_KEY": "value"}, wantPost: true},
		{name: "required private values missing", form: edgev1.ContainerURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var posted bool
			data := v1ConfiguredDataForTest(t, &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.Method + " " + req.URL.Path {
				case "GET " + hostv1.DiscoveryPath:
					return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
				case "GET /api/forms":
					return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":true,"interfaces":[]}],"nextCursor":null}`, tc.form)), nil
				case "POST /api/resources":
					posted = true
					var input hostv1.CreateResourceRequest
					if err := json.NewDecoder(req.Body).Decode(&input); err != nil || input.ClientReference == nil {
						t.Fatalf("invalid Create request: %v", err)
					}
					if tc.reference != "" && *input.ClientReference != tc.reference {
						t.Error("Create replaced the caller's reference")
					}
					if tc.privateInputs != nil && (input.PrivateInputs == nil || (*input.PrivateInputs)["API_KEY"] != tc.privateInputs["API_KEY"]) {
						t.Error("Create omitted the required private inputs")
					}
					return v1HTTPResponse(http.StatusBadGateway, ""), nil
				default:
					t.Fatalf("unexpected recovery request %s %s", req.Method, req.URL)
					return nil, nil
				}
			})})
			data.discovery.PrivateInputs = true
			data.runtimeInputNonce = "nonce"
			data.runtimeInputs = tc.privateInputs
			r, schema := v1ResourceForTest(t, data, tc.form)
			plan := v1PlanForTest(t, schema, "shared-name")
			if tc.reference != "" {
				plan = v1PlanWithReferenceForTest(t, schema, "shared-name", tc.reference)
			}
			if tc.form == edgev1.ContainerURL {
				spec, err := v1StateSpec(t.Context(), r.def, map[string]any{
					"image": "ghcr.io/example/container@sha256:" + strings.Repeat("a", 64), "httpPort": 8080,
					"healthPath": "/health", "workloadRevision": "r1", "requiredSensitiveVars": []any{"API_KEY"},
				})
				if err != nil {
					t.Fatal(err)
				}
				if d := plan.SetAttribute(t.Context(), path.Root("spec"), spec); d.HasError() {
					t.Fatal(d)
				}
			}
			var result resource.CreateResponse
			r.Create(t.Context(), resource.CreateRequest{Plan: plan}, &result)
			if !result.State.Raw.IsNull() || !result.Diagnostics.HasError() || posted != tc.wantPost {
				t.Fatalf("ambiguous or invalid create must fail closed: posted=%t, diagnostics=%v", posted, result.Diagnostics)
			}
		})
	}
}
