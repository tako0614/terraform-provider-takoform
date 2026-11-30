package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestV2ArtifactRevisionsReplaceChangedManifest(t *testing.T) {
	ctx := context.Background()
	server := providerserver.NewProtocol6(New("5.0.0")())()
	dynamic := func(value tftypes.Value) *tfprotov6.DynamicValue {
		t.Helper()
		result, err := tfprotov6.NewDynamicValue(value.Type(), value)
		if err != nil {
			t.Fatal(err)
		}
		return &result
	}

	for _, form := range []string{edgev2.WorkerBundleURL, edgev2.StaticAssetBundleURL, edgev2.SQLiteMigrationSetURL} {
		r, schema := v2TestResource(t, nil, form)
		plan := func(url, digest string) tfsdk.Plan {
			result := v2TestPlan(t, schema, "bundle")
			if diags := result.SetAttribute(ctx, path.Root("space"), types.StringValue("prod")); diags.HasError() {
				t.Fatal(diags)
			}
			spec, err := v2ObjectFromWire(ctx, r.def.spec, map[string]any{"artifact": map[string]any{"url": url, "sha256": digest}})
			if err != nil {
				t.Fatal(err)
			}
			if diags := result.SetAttribute(ctx, path.Root("spec"), spec); diags.HasError() {
				t.Fatal(diags)
			}
			return result
		}
		prior := plan("https://artifacts.example/first", strings.Repeat("a", 64))
		for _, tc := range []struct {
			name, url, digest string
			wantReplace       bool
		}{
			{"same", "https://artifacts.example/first", strings.Repeat("a", 64), false},
			{"url", "https://artifacts.example/second", strings.Repeat("a", 64), true},
			{"digest", "https://artifacts.example/first", strings.Repeat("b", 64), true},
		} {
			t.Run(r.def.typeName+"/"+tc.name, func(t *testing.T) {
				proposed := plan(tc.url, tc.digest)
				response, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
					TypeName: r.def.typeName, Config: dynamic(proposed.Raw), PriorState: dynamic(prior.Raw), ProposedNewState: dynamic(proposed.Raw),
				})
				if err != nil || len(response.Diagnostics) != 0 {
					t.Fatalf("plan diagnostics=%+v error=%v", response.Diagnostics, err)
				}
				want := tftypes.NewAttributePath().WithAttributeName("spec").WithAttributeName("artifact")
				if tc.wantReplace {
					if len(response.RequiresReplace) != 1 || !response.RequiresReplace[0].Equal(want) {
						t.Fatalf("changed immutable artifact replacement=%v, want %v", response.RequiresReplace, want)
					}
				} else if len(response.RequiresReplace) != 0 {
					t.Fatalf("unchanged artifact replacement=%v", response.RequiresReplace)
				}
			})
		}
	}
}

func TestV2ArtifactRevisionsRefuseDirectUpdateBeforeIntent(t *testing.T) {
	for _, form := range []string{edgev2.WorkerBundleURL, edgev2.StaticAssetBundleURL, edgev2.SQLiteMigrationSetURL} {
		t.Run(form, func(t *testing.T) {
			ctx := context.Background()
			var mutations atomic.Int32
			priorArtifact := map[string]any{"url": "https://artifacts.example/first", "sha256": strings.Repeat("a", 64)}
			var server *httptest.Server
			server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case req.Method == http.MethodGet && req.URL.Path == hostv2.DiscoveryPath:
					_ = json.NewEncoder(w).Encode(hostv2.Discovery{
						API: hostv2.APIVersion, BaseURL: server.URL + "/api/v2", Documentation: "https://host.example/docs",
						Authentication: hostv2.Authentication{Schemes: []string{"Bearer"}, Documentation: "https://host.example/auth"},
						Limits:         hostv2.Limits{MaxRequestBytes: 65536, MaxPageSize: 50, ReplayWindowSeconds: 3600},
					})
				case req.Method == http.MethodGet && req.URL.Path == "/api/v2/resources/uid-1":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"uid": "uid-1", "form": form, "space": "prod", "name": "bundle", "generation": 1,
						"observedGeneration": 1, "observedAt": "2026-11-30T00:00:00Z", "phase": "idle",
						"spec": map[string]any{"artifact": priorArtifact}, "observed": map[string]any{}, "output": map[string]any{},
					})
				default:
					mutations.Add(1)
					t.Errorf("unexpected Host mutation: %s %s", req.Method, req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			defer server.Close()

			data := v2TestData(t, server)
			r, schema := v2TestResource(t, data, form)
			target := r.target("prod", "bundle")
			if _, err := data.store.BindImportedResource(ctx, intentv2.ImportRequest{Target: target, UID: "uid-1", Form: form, Evidence: intentv2.ImportEvidence{
				HostAPI: data.hostAPIRoot, Path: "/resources/uid-1", StatusCode: 200, UID: "uid-1", Form: form, Space: "prod", Name: "bundle", Generation: 1,
			}}); err != nil {
				t.Fatal(err)
			}
			state := tfsdk.State{Schema: schema.Schema, Raw: v2RawState(t, schema)}
			for key, value := range map[string]string{
				"name": "bundle", "space": "prod", "uid": "uid-1", "form_url": form,
				"host_api_root": data.hostAPIRoot, "store_id": data.storeID, "phase": "idle",
			} {
				if diags := state.SetAttribute(ctx, path.Root(key), types.StringValue(value)); diags.HasError() {
					t.Fatal(diags)
				}
			}
			if diags := state.SetAttribute(ctx, path.Root("generation"), types.Int64Value(1)); diags.HasError() {
				t.Fatal(diags)
			}
			plan := v2TestPlan(t, schema, "bundle")
			if diags := plan.SetAttribute(ctx, path.Root("space"), types.StringValue("prod")); diags.HasError() {
				t.Fatal(diags)
			}
			spec, err := v2ObjectFromWire(ctx, r.def.spec, map[string]any{"artifact": map[string]any{
				"url": "https://artifacts.example/second", "sha256": strings.Repeat("a", 64),
			}})
			if err != nil {
				t.Fatal(err)
			}
			if diags := plan.SetAttribute(ctx, path.Root("spec"), spec); diags.HasError() {
				t.Fatal(diags)
			}
			response := resource.UpdateResponse{State: state}
			r.Update(ctx, resource.UpdateRequest{State: state, Plan: plan}, &response)
			if !response.Diagnostics.HasError() || mutations.Load() != 0 || !response.State.Raw.Equal(state.Raw) {
				t.Fatalf("changed artifact update was not fenced: diagnostics=%v mutations=%d", response.Diagnostics, mutations.Load())
			}
			history, err := data.store.Read(ctx, target)
			if err != nil || len(history) != 0 {
				t.Fatalf("changed artifact created intent: history=%v error=%v", history, err)
			}
		})
	}
}

func TestV2StaticAssetReplacementDeletesOldUID(t *testing.T) {
	const form = edgev2.StaticAssetBundleURL
	ctx := context.Background()
	var deleted atomic.Bool
	var deleteCalls, wrongMutations atomic.Int32
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == http.MethodGet && req.URL.Path == hostv2.DiscoveryPath:
			_ = json.NewEncoder(w).Encode(hostv2.Discovery{
				API: hostv2.APIVersion, BaseURL: server.URL + "/api/v2", Documentation: "https://host.example/docs",
				Authentication: hostv2.Authentication{Schemes: []string{"Bearer"}, Documentation: "https://host.example/auth"},
				Limits:         hostv2.Limits{MaxRequestBytes: 65536, MaxPageSize: 50, ReplayWindowSeconds: 3600},
			})
		case req.Method == http.MethodGet && req.URL.Path == "/api/v2/resources/uid-old":
			if deleted.Load() {
				v2WriteNotFound(w)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"uid": "uid-old", "form": form, "space": "prod", "name": "site-assets", "generation": 1,
				"observedGeneration": 1, "observedAt": "2026-11-30T00:00:00Z", "phase": "idle",
				"spec": map[string]any{"artifact": map[string]any{
					"url": "https://artifacts.example/old", "sha256": strings.Repeat("a", 64),
				}}, "observed": map[string]any{}, "output": map[string]any{}, "lastOperation": "op-original",
			})
		case req.Method == http.MethodDelete && req.URL.Path == "/api/v2/resources/uid-old":
			if req.Header.Get("Takoform-Expected-Generation") != "1" || req.Header.Get("Idempotency-Key") == "" {
				t.Errorf("old UID Delete lacked generation or idempotency fence")
			}
			deleteCalls.Add(1)
			deleted.Store(true)
			w.Header().Set("Location", server.URL+"/api/v2/operations/op-delete")
			v2WriteOperationFor(w, "op-delete", "uid-old", "delete", 2, "succeeded", "complete")
		case req.Method == http.MethodGet && req.URL.Path == "/api/v2/operations/op-delete":
			v2WriteOperationFor(w, "op-delete", "uid-old", "delete", 2, "succeeded", "complete")
		default:
			wrongMutations.Add(1)
			t.Errorf("replacement targeted another Host resource: %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	data := v2TestData(t, server)
	r, schema := v2TestResource(t, data, form)
	target := r.target("prod", "site-assets")
	if _, err := data.store.BindImportedResource(ctx, intentv2.ImportRequest{Target: target, UID: "uid-old", Form: form, Evidence: intentv2.ImportEvidence{
		HostAPI: data.hostAPIRoot, Path: "/resources/uid-old", StatusCode: 200, UID: "uid-old", Form: form,
		Space: "prod", Name: "site-assets", Generation: 1,
	}}); err != nil {
		t.Fatal(err)
	}
	oldState := tfsdk.State{Schema: schema.Schema, Raw: v2RawState(t, schema)}
	for key, value := range map[string]string{
		"name": "site-assets", "space": "prod", "uid": "uid-old", "form_url": form,
		"host_api_root": data.hostAPIRoot, "store_id": data.storeID, "phase": "idle",
	} {
		if diags := oldState.SetAttribute(ctx, path.Root(key), types.StringValue(value)); diags.HasError() {
			t.Fatal(diags)
		}
	}
	if diags := oldState.SetAttribute(ctx, path.Root("generation"), types.Int64Value(1)); diags.HasError() {
		t.Fatal(diags)
	}
	response := resource.DeleteResponse{State: oldState}
	r.Delete(ctx, resource.DeleteRequest{State: oldState}, &response)
	if response.Diagnostics.HasError() || !response.State.Raw.IsNull() || deleteCalls.Load() != 1 || wrongMutations.Load() != 0 {
		t.Fatalf("replacement Delete did not clear only old UID: diagnostics=%v stateNull=%t deleteCalls=%d wrongMutations=%d",
			response.Diagnostics, response.State.Raw.IsNull(), deleteCalls.Load(), wrongMutations.Load())
	}
	history, err := data.store.Read(ctx, target)
	if err != nil || len(history) != 1 || history[0].Status != intentv2.StatusDeleteConfirmed || history[0].UID != "uid-old" {
		t.Fatalf("old UID deletion not confirmed in intent store: history=%v error=%v", history, err)
	}
}
