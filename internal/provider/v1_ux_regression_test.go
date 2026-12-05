package provider

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

func v1DynamicValueForTest(t *testing.T, value tftypes.Value) *tfprotov6.DynamicValue {
	t.Helper()
	result, err := tfprotov6.NewDynamicValue(value.Type(), value)
	if err != nil {
		t.Fatal(err)
	}
	return &result
}

func v1ProtoServerForTest(t *testing.T, client *http.Client, providerValues map[string]tftypes.Value) tfprotov6.ProviderServer {
	t.Helper()
	p := NewV1WithHTTPClient("test", client)()
	server := providerserver.NewProtocol6(p)()
	providerSchema := v1ProviderSchemaForTest(t, p)
	configured, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
		Config: v1DynamicValueForTest(t, v1ProviderRawConfig(t, providerSchema.Schema, providerValues)),
	})
	if err != nil || len(configured.Diagnostics) != 0 {
		t.Fatalf("ConfigureProvider failed: err=%v diags=%v", err, configured.Diagnostics)
	}
	return server
}

func TestV1ConfigureDiscoveryConnectionErrorPreservesCause(t *testing.T) {
	connRefused := errors.New("dial tcp 127.0.0.1:8787: connect: connection refused")
	client := &http.Client{Transport: v1RoundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, connRefused
	})}
	p := NewV1WithHTTPClient("test", client)()
	server := providerserver.NewProtocol6(p)()
	providerSchema := v1ProviderSchemaForTest(t, p)

	resp, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
		Config: v1DynamicValueForTest(t, v1ProviderRawConfig(t, providerSchema.Schema, map[string]tftypes.Value{
			"endpoint":                tftypes.NewValue(tftypes.String, "http://127.0.0.1:8787"),
			"allow_insecure_loopback": tftypes.NewValue(tftypes.Bool, true),
		})),
	})
	if err != nil || len(resp.Diagnostics) == 0 {
		t.Fatalf("expected discovery diagnostic, got err=%v diags=%v", err, resp.Diagnostics)
	}
	detail := resp.Diagnostics[0].Detail
	if !strings.Contains(detail, "connection refused") {
		t.Fatalf("discovery diagnostic lost underlying connection error: %q", detail)
	}
	if strings.Contains(strings.ToLower(detail), "ambiguous create") {
		t.Fatalf("discovery diagnostic must not report ambiguous create transport failure: %q", detail)
	}
}

func TestV1RuntimeInputNonceDiagnosticPathAndMessage(t *testing.T) {
	var discoveryCalls int
	client := &http.Client{Transport: v1RoundTripFunc(func(*http.Request) (*http.Response, error) {
		discoveryCalls++
		return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
	})}
	p := NewV1WithHTTPClient("test", client)()
	server := providerserver.NewProtocol6(p)()
	providerSchema := v1ProviderSchemaForTest(t, p)

	nonceAttrPath := tftypes.NewAttributePath().WithAttributeName("runtime_input_nonce")
	inputsAttrPath := tftypes.NewAttributePath().WithAttributeName("runtime_inputs")

	for _, tc := range []struct {
		name      string
		values    map[string]tftypes.Value
		wantPath  *tftypes.AttributePath
		wantParts []string
	}{
		{
			name: "non-canonical trailing unused padding bits",
			values: map[string]tftypes.Value{
				"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
				"runtime_input_nonce": tftypes.NewValue(tftypes.String, "0123456789abcdef012345"),
			},
			wantPath:  nonceAttrPath,
			wantParts: []string{"base64url", "16 bytes", "padding bits", "openssl rand -base64 16"},
		},
		{
			name: "too short nonce",
			values: map[string]tftypes.Value{
				"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
				"runtime_input_nonce": tftypes.NewValue(tftypes.String, "short-nonce"),
			},
			wantPath:  nonceAttrPath,
			wantParts: []string{"base64url", "22..128"},
		},
		{
			name: "padded base64url nonce",
			values: map[string]tftypes.Value{
				"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
				"runtime_input_nonce": tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA=="),
			},
			wantPath:  nonceAttrPath,
			wantParts: []string{"unpadded base64url"},
		},
		{
			name: "missing nonce when runtime_inputs provided",
			values: map[string]tftypes.Value{
				"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
				"runtime_inputs": tftypes.NewValue(
					tftypes.Map{ElementType: tftypes.String},
					map[string]tftypes.Value{"API_KEY": tftypes.NewValue(tftypes.String, "secret")},
				),
			},
			wantPath:  nonceAttrPath,
			wantParts: []string{"runtime_input_nonce", "base64url"},
		},
		{
			name: "invalid runtime_inputs key keeps runtime_inputs attribute path",
			values: map[string]tftypes.Value{
				"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
				"runtime_input_nonce": tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA"),
				"runtime_inputs": tftypes.NewValue(
					tftypes.Map{ElementType: tftypes.String},
					map[string]tftypes.Value{"bad-key": tftypes.NewValue(tftypes.String, "secret")},
				),
			},
			wantPath:  inputsAttrPath,
			wantParts: []string{"binding name"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
				Config: v1DynamicValueForTest(t, v1ProviderRawConfig(t, providerSchema.Schema, tc.values)),
			})
			if err != nil || len(resp.Diagnostics) == 0 {
				t.Fatalf("expected error diagnostic, got err=%v diags=%v", err, resp.Diagnostics)
			}
			got := resp.Diagnostics[0]
			if !got.Attribute.Equal(tc.wantPath) {
				t.Fatalf("diagnostic attribute path = %v, want %v (summary=%q detail=%q)", got.Attribute, tc.wantPath, got.Summary, got.Detail)
			}
			for _, part := range tc.wantParts {
				if !strings.Contains(got.Detail, part) {
					t.Errorf("diagnostic detail %q missing expected guidance %q", got.Detail, part)
				}
			}
		})
	}
	if discoveryCalls != 0 {
		t.Fatalf("invalid runtime input config made %d discovery calls", discoveryCalls)
	}

	// Valid canonical nonce succeeds.
	okResp, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
		Config: v1DynamicValueForTest(t, v1ProviderRawConfig(t, providerSchema.Schema, map[string]tftypes.Value{
			"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
			"runtime_input_nonce": tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA"),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{"API_KEY": tftypes.NewValue(tftypes.String, "secret")},
			),
		})),
	})
	if err != nil || len(okResp.Diagnostics) != 0 {
		t.Fatalf("valid canonical nonce rejected: err=%v diags=%v", err, okResp.Diagnostics)
	}
}

func TestV1InPlaceQueueUpdatePlanPreservesIdentityAndBilling(t *testing.T) {
	const (
		form = edgev1.AtLeastOnceQueueURL
		now  = "2026-12-04T10:00:00Z"
	)
	settlementDiscovery := strings.TrimSuffix(v1TestDiscovery, "}") +
		`,"settlement":{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://host.example/terms","reconcileLimitSeconds":30,"usageDelayLimitSeconds":30,"paymentMethods":[]}}`

	makeState := func(t *testing.T, def v1FormDef, schemaResp tfsdk.State, record hostv1.Resource) tftypes.Value {
		t.Helper()
		state := schemaResp
		var diags diag.Diagnostics
		v1WriteResource(t.Context(), &state, def, record, &diags)
		if diags.HasError() {
			t.Fatal(diags)
		}
		return state.Raw
	}

	def := v1FormByURLForTest(t, form)
	resSchema := v1SchemaForTest(t, &v1Resource{def: def})
	emptyState := func() tfsdk.State {
		return tfsdk.State{Schema: resSchema.Schema, Raw: v1RawResource(t, resSchema, nil)}
	}
	specFor := func(t *testing.T, retention int) tftypes.Value {
		t.Helper()
		p := v1PlanForTest(t, resSchema, "my-queue")
		v, err := v1StateSpec(t.Context(), def, map[string]any{"deliveryDelaySeconds": 0, "messageRetentionSeconds": retention})
		if err != nil {
			t.Fatal(err)
		}
		if d := p.SetAttribute(t.Context(), path.Root("spec"), v); d.HasError() {
			t.Fatal(d)
		}
		return p.Raw
	}

	t.Run("paid metered queue spec update keeps client_reference and billing known", func(t *testing.T) {
		var offeringCalls atomic.Int32
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, settlementDiscovery), nil
			case "GET /api/offerings/queue-paid/revisions/rev-1":
				offeringCalls.Add(1)
				return v1HTTPResponse(http.StatusOK, `{"id":"queue-paid","revision":"rev-1","form":"`+form+`","pricing":"metered","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		server := v1ProtoServerForTest(t, client, map[string]tftypes.Value{
			"endpoint":                tftypes.NewValue(tftypes.String, "https://host.example"),
			"settlement_allowance_id": tftypes.NewValue(tftypes.String, "allow-1"),
		})
		prior := makeState(t, def, emptyState(), hostv1.Resource{
			UID: "queue-uid", Name: "my-queue", Form: form, ClientReference: ptrV1String("ref-uuid-1"),
			Generation: 1, Phase: "idle", Spec: map[string]any{"messageRetentionSeconds": 3600},
			Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{"messageRetentionSeconds": 3600}},
			Observed:  map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
			Billing: &hostv1.ResourceBilling{
				Offering: hostv1.OfferingRef{ID: "queue-paid", Revision: "rev-1"}, AllowanceID: ptrV1String("allow-1"), ExitGraceSeconds: 30,
			},
		})
		cfg := specFor(t, 7200)
		// OpenTofu sends prior values for Optional+Computed attrs in ProposedNewState while Config has them null.
		var priorAttrs, proposedAttrs map[string]tftypes.Value
		if err := prior.As(&priorAttrs); err != nil {
			t.Fatal(err)
		}
		if err := cfg.As(&proposedAttrs); err != nil {
			t.Fatal(err)
		}
		proposedAttrs = maps.Clone(proposedAttrs)
		for _, k := range []string{"id", "client_reference", "offering_id", "offering_revision", "allowance_id", "generation", "confirmed_generation", "phase", "observed_json", "output_json", "last_operation"} {
			proposedAttrs[k] = priorAttrs[k]
		}
		proposed := tftypes.NewValue(cfg.Type(), proposedAttrs)

		resp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
			TypeName:         def.typeName,
			PriorState:       v1DynamicValueForTest(t, prior),
			ProposedNewState: v1DynamicValueForTest(t, proposed),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(resp.Diagnostics) != 0 || len(resp.RequiresReplace) != 0 {
			t.Fatalf("PlanResourceChange failed: err=%v diags=%v replace=%v", err, resp.Diagnostics, resp.RequiresReplace)
		}
		planned, err := resp.PlannedState.Unmarshal(cfg.Type())
		if err != nil {
			t.Fatal(err)
		}
		var attrs map[string]tftypes.Value
		if err := planned.As(&attrs); err != nil {
			t.Fatal(err)
		}
		for attrName, want := range map[string]string{
			"id":                "queue-uid",
			"client_reference":  "ref-uuid-1",
			"offering_id":       "queue-paid",
			"offering_revision": "rev-1",
			"allowance_id":      "allow-1",
		} {
			if !attrs[attrName].IsKnown() || attrs[attrName].IsNull() {
				t.Fatalf("planned %s = %v, want known %q", attrName, attrs[attrName], want)
			}
			var got string
			if err := attrs[attrName].As(&got); err != nil || got != want {
				t.Fatalf("planned %s = %q (%v), want %q", attrName, got, err, want)
			}
		}
		if offeringCalls.Load() != 1 {
			t.Fatalf("offering lookup calls = %d, want 1", offeringCalls.Load())
		}
	})

	t.Run("free queue spec update keeps billing known without HTTP lookup", func(t *testing.T) {
		var offeringCalls atomic.Int32
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, settlementDiscovery), nil
			default:
				offeringCalls.Add(1)
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		server := v1ProtoServerForTest(t, client, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
		})
		prior := makeState(t, def, emptyState(), hostv1.Resource{
			UID: "queue-uid", Name: "my-queue", Form: form, ClientReference: ptrV1String("ref-uuid-2"),
			Generation: 1, Phase: "idle", Spec: map[string]any{"messageRetentionSeconds": 3600},
			Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{"messageRetentionSeconds": 3600}},
			Observed:  map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
			Billing: &hostv1.ResourceBilling{Offering: hostv1.OfferingRef{ID: "queue-free", Revision: "rev-1"}, ExitGraceSeconds: 30},
		})
		cfg := specFor(t, 7200)
		resp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
			TypeName:         def.typeName,
			PriorState:       v1DynamicValueForTest(t, prior),
			ProposedNewState: v1DynamicValueForTest(t, cfg),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(resp.Diagnostics) != 0 {
			t.Fatalf("PlanResourceChange failed: err=%v diags=%v", err, resp.Diagnostics)
		}
		planned, err := resp.PlannedState.Unmarshal(cfg.Type())
		if err != nil {
			t.Fatal(err)
		}
		var attrs map[string]tftypes.Value
		if err := planned.As(&attrs); err != nil {
			t.Fatal(err)
		}
		for attrName, want := range map[string]string{
			"client_reference":  "ref-uuid-2",
			"offering_id":       "queue-free",
			"offering_revision": "rev-1",
		} {
			var got string
			if !attrs[attrName].IsKnown() || attrs[attrName].As(&got) != nil || got != want {
				t.Fatalf("planned %s = %v, want %q", attrName, attrs[attrName], want)
			}
		}
		if !attrs["allowance_id"].IsKnown() || !attrs["allowance_id"].IsNull() {
			t.Fatalf("planned allowance_id = %v, want known null", attrs["allowance_id"])
		}
		if offeringCalls.Load() != 0 {
			t.Fatalf("free queue with no prior allowance made %d offering calls, want 0", offeringCalls.Load())
		}
	})

	t.Run("switching offering_id under real OpenTofu ProposedNewState (paid->paid, paid->free, revision change)", func(t *testing.T) {
		simulateProposed := func(t *testing.T, prior, cfg tftypes.Value) tftypes.Value {
			t.Helper()
			var priorAttrs, cfgAttrs map[string]tftypes.Value
			if err := prior.As(&priorAttrs); err != nil {
				t.Fatal(err)
			}
			if err := cfg.As(&cfgAttrs); err != nil {
				t.Fatal(err)
			}
			proposedAttrs := maps.Clone(cfgAttrs)
			// Real OpenTofu copies prior values for Optional+Computed and Computed attributes
			// when they are null in Config!
			for _, k := range []string{"id", "client_reference", "offering_id", "offering_revision", "allowance_id", "generation", "confirmed_generation", "phase", "observed_json", "output_json", "last_operation"} {
				if proposedAttrs[k].IsNull() {
					proposedAttrs[k] = priorAttrs[k]
				}
			}
			return tftypes.NewValue(cfg.Type(), proposedAttrs)
		}

		for _, tc := range []struct {
			name            string
			targetOffering  string
			targetRevision  string
			targetPricing   string
			wantRevUnknown  bool
			wantAllowUnk    bool
			wantFinalRev    string
			wantFinalAllow  string
			wantFinalIsNull bool
		}{
			{
				name:           "paid to paid switch",
				targetOffering: "queue-paid-v2",
				targetPricing:  "metered",
				wantRevUnknown: true,
				wantAllowUnk:   true,
				wantFinalRev:   "rev-2",
				wantFinalAllow: "allow-default",
			},
			{
				name:            "paid to free switch",
				targetOffering:  "queue-free",
				targetPricing:   "free",
				wantRevUnknown:  true,
				wantAllowUnk:    true,
				wantFinalRev:    "rev-free-1",
				wantFinalIsNull: true,
			},
			{
				name:           "same paid offering revision change",
				targetOffering: "queue-paid",
				targetRevision: "rev-2",
				targetPricing:  "metered",
				wantRevUnknown: false,
				wantAllowUnk:   true,
				wantFinalRev:   "rev-2",
				wantFinalAllow: "allow-default",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var billingWrites int
				record := hostv1.Resource{
					UID: "queue-uid", Name: "my-queue", Form: form, ClientReference: ptrV1String("ref-uuid-3"),
					Generation: 1, Phase: "idle", Spec: map[string]any{"messageRetentionSeconds": 3600},
					Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{"messageRetentionSeconds": 3600}},
					Observed:  map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
					Billing: &hostv1.ResourceBilling{
						Offering: hostv1.OfferingRef{ID: "queue-paid", Revision: "rev-1"}, AllowanceID: ptrV1String("allow-old"), ExitGraceSeconds: 30,
					},
				}
				client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
					switch req.Method + " " + req.URL.Path {
					case "GET " + hostv1.DiscoveryPath:
						return v1HTTPResponse(http.StatusOK, settlementDiscovery), nil
					case "GET /api/offerings":
						return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"id":%q,"revision":%q,"form":%q,"pricing":%q,"asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}],"nextCursor":null}`, tc.targetOffering, tc.wantFinalRev, form, tc.targetPricing)), nil
					case "GET /api/offerings/queue-paid/revisions/rev-2":
						return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"id":"queue-paid","revision":"rev-2","form":%q,"pricing":"metered","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`, form)), nil
					case "POST /api/resources/queue-uid/billing":
						billingWrites++
						record.Generation = 2
						record.Billing.Offering = hostv1.OfferingRef{ID: tc.targetOffering, Revision: tc.wantFinalRev}
						if tc.wantFinalIsNull {
							record.Billing.AllowanceID = nil
						} else {
							record.Billing.AllowanceID = ptrV1String(tc.wantFinalAllow)
						}
						return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
					default:
						t.Fatalf("unexpected request %s %s", req.Method, req.URL)
						return nil, nil
					}
				})}
				server := v1ProtoServerForTest(t, client, map[string]tftypes.Value{
					"endpoint":                tftypes.NewValue(tftypes.String, "https://host.example"),
					"settlement_allowance_id": tftypes.NewValue(tftypes.String, "allow-default"),
				})
				prior := makeState(t, def, emptyState(), record)
				baseCfg := specFor(t, 3600)
				var cfgAttrs map[string]tftypes.Value
				if err := baseCfg.As(&cfgAttrs); err != nil {
					t.Fatal(err)
				}
				cfgAttrs = maps.Clone(cfgAttrs)
				cfgAttrs["offering_id"] = tftypes.NewValue(tftypes.String, tc.targetOffering)
				if tc.targetRevision != "" {
					cfgAttrs["offering_revision"] = tftypes.NewValue(tftypes.String, tc.targetRevision)
				}
				cfg := tftypes.NewValue(baseCfg.Type(), cfgAttrs)
				proposed := simulateProposed(t, prior, cfg)

				planResp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
					TypeName:         def.typeName,
					PriorState:       v1DynamicValueForTest(t, prior),
					ProposedNewState: v1DynamicValueForTest(t, proposed),
					Config:           v1DynamicValueForTest(t, cfg),
				})
				if err != nil || len(planResp.Diagnostics) != 0 {
					t.Fatalf("PlanResourceChange failed: err=%v diags=%v", err, planResp.Diagnostics)
				}
				planned, err := planResp.PlannedState.Unmarshal(cfg.Type())
				if err != nil {
					t.Fatal(err)
				}
				var attrs map[string]tftypes.Value
				if err := planned.As(&attrs); err != nil {
					t.Fatal(err)
				}
				var gotRef, gotOffering string
				if !attrs["client_reference"].IsKnown() || attrs["client_reference"].As(&gotRef) != nil || gotRef != "ref-uuid-3" {
					t.Fatalf("client_reference = %v, want ref-uuid-3", attrs["client_reference"])
				}
				if !attrs["offering_id"].IsKnown() || attrs["offering_id"].As(&gotOffering) != nil || gotOffering != tc.targetOffering {
					t.Fatalf("offering_id = %v, want %q", attrs["offering_id"], tc.targetOffering)
				}
				if attrs["offering_revision"].IsKnown() == tc.wantRevUnknown {
					t.Fatalf("offering_revision = %v, want unknown=%t", attrs["offering_revision"], tc.wantRevUnknown)
				}
				if attrs["allowance_id"].IsKnown() == tc.wantAllowUnk {
					t.Fatalf("allowance_id = %v, want unknown=%t", attrs["allowance_id"], tc.wantAllowUnk)
				}
				if attrs["generation"].IsKnown() {
					t.Fatalf("generation must be unknown when billing changes, got %v", attrs["generation"])
				}

				// Apply the exact planned state to verify zero plan-vs-apply inconsistency!
				applyResp, err := server.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
					TypeName:     def.typeName,
					PriorState:   v1DynamicValueForTest(t, prior),
					PlannedState: planResp.PlannedState,
					Config:       v1DynamicValueForTest(t, cfg),
				})
				if err != nil || len(applyResp.Diagnostics) != 0 || billingWrites != 1 {
					t.Fatalf("ApplyResourceChange failed: err=%v diags=%v writes=%d", err, applyResp.Diagnostics, billingWrites)
				}
				newState, err := applyResp.NewState.Unmarshal(cfg.Type())
				if err != nil {
					t.Fatal(err)
				}
				var finalAttrs map[string]tftypes.Value
				if err := newState.As(&finalAttrs); err != nil {
					t.Fatal(err)
				}
				var finalRev string
				if err := finalAttrs["offering_revision"].As(&finalRev); err != nil || finalRev != tc.wantFinalRev {
					t.Fatalf("applied offering_revision = %q (%v), want %q", finalRev, err, tc.wantFinalRev)
				}
				if tc.wantFinalIsNull {
					if !finalAttrs["allowance_id"].IsNull() {
						t.Fatalf("applied allowance_id = %v, want null", finalAttrs["allowance_id"])
					}
				} else {
					var finalAllow string
					if err := finalAttrs["allowance_id"].As(&finalAllow); err != nil || finalAllow != tc.wantFinalAllow {
						t.Fatalf("applied allowance_id = %q (%v), want %q", finalAllow, err, tc.wantFinalAllow)
					}
				}
			})
		}
	})

	t.Run("free offering spec update with removed allowance_id plans detach cleanly", func(t *testing.T) {
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, settlementDiscovery), nil
			case "GET /api/offerings/queue-free/revisions/rev-1":
				return v1HTTPResponse(http.StatusOK, `{"id":"queue-free","revision":"rev-1","form":"`+form+`","pricing":"free","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		server := v1ProtoServerForTest(t, client, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
		})
		prior := makeState(t, def, emptyState(), hostv1.Resource{
			UID: "queue-uid", Name: "my-queue", Form: form, ClientReference: ptrV1String("ref-uuid-4"),
			Generation: 1, Phase: "idle", Spec: map[string]any{"messageRetentionSeconds": 3600},
			Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{"messageRetentionSeconds": 3600}},
			Observed:  map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
			Billing: &hostv1.ResourceBilling{
				Offering: hostv1.OfferingRef{ID: "queue-free", Revision: "rev-1"}, AllowanceID: ptrV1String("old-allow"), ExitGraceSeconds: 30,
			},
		})
		cfg := specFor(t, 7200)
		resp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
			TypeName:         def.typeName,
			PriorState:       v1DynamicValueForTest(t, prior),
			ProposedNewState: v1DynamicValueForTest(t, cfg),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(resp.Diagnostics) != 0 {
			t.Fatalf("PlanResourceChange failed: err=%v diags=%v", err, resp.Diagnostics)
		}
		planned, err := resp.PlannedState.Unmarshal(cfg.Type())
		if err != nil {
			t.Fatal(err)
		}
		var attrs map[string]tftypes.Value
		if err := planned.As(&attrs); err != nil {
			t.Fatal(err)
		}
		if !attrs["allowance_id"].IsKnown() || !attrs["allowance_id"].IsNull() {
			t.Fatalf("planned allowance_id = %v, want known null detach", attrs["allowance_id"])
		}
		var gotOffering string
		if !attrs["offering_id"].IsKnown() || attrs["offering_id"].As(&gotOffering) != nil || gotOffering != "queue-free" {
			t.Fatalf("planned offering_id = %v, want queue-free", attrs["offering_id"])
		}
	})
}

func TestV1OfferingRevisionCacheDeduplicatesHTTPRequests(t *testing.T) {
	const (
		queueForm  = edgev1.AtLeastOnceQueueURL
		workerForm = edgev1.ModuleWorkerURL
		now        = "2026-12-04T10:00:00Z"
	)
	settlementDiscovery := strings.TrimSuffix(v1TestDiscovery, "}") +
		`,"settlement":{"publicOfferings":true,"taxMode":"exclusive","termsUrl":"https://host.example/terms","reconcileLimitSeconds":30,"usageDelayLimitSeconds":30,"paymentMethods":[]}}`

	var queueOfferingCalls, workerOfferingCalls atomic.Int32
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.Method + " " + req.URL.Path {
		case "GET " + hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, settlementDiscovery), nil
		case "GET /api/offerings/queue-paid/revisions/rev-1":
			queueOfferingCalls.Add(1)
			return v1HTTPResponse(http.StatusOK, `{"id":"queue-paid","revision":"rev-1","form":"`+queueForm+`","pricing":"metered","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
		case "GET /api/offerings/worker-paid/revisions/rev-2":
			workerOfferingCalls.Add(1)
			return v1HTTPResponse(http.StatusOK, `{"id":"worker-paid","revision":"rev-2","form":"`+workerForm+`","pricing":"metered","asset":"USD","taxMode":"exclusive","billingPrecision":2,"components":[],"acceptedMethods":[],"exitGraceSeconds":30,"termsUrl":"https://host.example/terms"}`), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})}
	server := v1ProtoServerForTest(t, client, map[string]tftypes.Value{
		"endpoint":                tftypes.NewValue(tftypes.String, "https://host.example"),
		"settlement_allowance_id": tftypes.NewValue(tftypes.String, "allow-1"),
	})

	queueDef := v1FormByURLForTest(t, queueForm)
	queueSchema := v1SchemaForTest(t, &v1Resource{def: queueDef})
	workerDef := v1FormByURLForTest(t, workerForm)
	workerSchema := v1SchemaForTest(t, &v1Resource{def: workerDef})

	planQueue := func(i int) error {
		state := tfsdk.State{Schema: queueSchema.Schema, Raw: v1RawResource(t, queueSchema, nil)}
		var diags diag.Diagnostics
		v1WriteResource(t.Context(), &state, queueDef, hostv1.Resource{
			UID: fmt.Sprintf("queue-%d", i), Name: fmt.Sprintf("q-%d", i), Form: queueForm,
			ClientReference: ptrV1String(fmt.Sprintf("ref-q-%d", i)), Generation: 1, Phase: "idle",
			Spec:      map[string]any{"messageRetentionSeconds": 3600},
			Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{"messageRetentionSeconds": 3600}},
			Observed:  map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
			Billing: &hostv1.ResourceBilling{
				Offering: hostv1.OfferingRef{ID: "queue-paid", Revision: "rev-1"}, AllowanceID: ptrV1String("allow-1"), ExitGraceSeconds: 30,
			},
		}, &diags)
		if diags.HasError() {
			return fmt.Errorf("write queue state: %v", diags)
		}
		cfgPlan := v1PlanForTest(t, queueSchema, fmt.Sprintf("q-%d", i))
		specVal, err := v1StateSpec(t.Context(), queueDef, map[string]any{"deliveryDelaySeconds": 0, "messageRetentionSeconds": 3600})
		if err != nil {
			return err
		}
		if d := cfgPlan.SetAttribute(t.Context(), path.Root("spec"), specVal); d.HasError() {
			return fmt.Errorf("set queue spec: %v", d)
		}
		resp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
			TypeName:         queueDef.typeName,
			PriorState:       v1DynamicValueForTest(t, state.Raw),
			ProposedNewState: v1DynamicValueForTest(t, state.Raw),
			Config:           v1DynamicValueForTest(t, cfgPlan.Raw),
		})
		if err != nil || len(resp.Diagnostics) != 0 {
			return fmt.Errorf("PlanResourceChange queue %d: err=%v diags=%v", i, err, resp.Diagnostics)
		}
		return nil
	}

	planWorker := func(i int) error {
		state := tfsdk.State{Schema: workerSchema.Schema, Raw: v1RawResource(t, workerSchema, nil)}
		var diags diag.Diagnostics
		v1WriteResource(t.Context(), &state, workerDef, hostv1.Resource{
			UID: fmt.Sprintf("worker-%d", i), Name: fmt.Sprintf("w-%d", i), Form: workerForm,
			ClientReference: ptrV1String(fmt.Sprintf("ref-w-%d", i)), Generation: 1, Phase: "idle",
			Spec: map[string]any{}, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: map[string]any{}},
			Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
			Billing: &hostv1.ResourceBilling{
				Offering: hostv1.OfferingRef{ID: "worker-paid", Revision: "rev-2"}, AllowanceID: ptrV1String("allow-1"), ExitGraceSeconds: 30,
			},
		}, &diags)
		if diags.HasError() {
			return fmt.Errorf("write worker state: %v", diags)
		}
		cfg := v1PlanForTest(t, workerSchema, fmt.Sprintf("w-%d", i)).Raw
		resp, err := server.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
			TypeName:         workerDef.typeName,
			PriorState:       v1DynamicValueForTest(t, state.Raw),
			ProposedNewState: v1DynamicValueForTest(t, state.Raw),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil || len(resp.Diagnostics) != 0 {
			return fmt.Errorf("PlanResourceChange worker %d: err=%v diags=%v", i, err, resp.Diagnostics)
		}
		return nil
	}

	// Concurrent fan-out simulates OpenTofu planning many resources in parallel.
	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := range 12 {
		wg.Go(func() {
			if err := planQueue(i); err != nil {
				errs <- err
			}
		})
		wg.Go(func() {
			if err := planWorker(i); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	// Additional sequential calls also hit cache.
	for i := range 4 {
		if err := planQueue(100 + i); err != nil {
			t.Fatal(err)
		}
		if err := planWorker(100 + i); err != nil {
			t.Fatal(err)
		}
	}

	if got := queueOfferingCalls.Load(); got != 1 {
		t.Fatalf("GET /offerings/queue-paid/revisions/rev-1 calls = %d, want 1", got)
	}
	if got := workerOfferingCalls.Load(); got != 1 {
		t.Fatalf("GET /offerings/worker-paid/revisions/rev-2 calls = %d, want 1", got)
	}
}

func TestV1ModifyPlanFailFastStaticValidationWithUnknownSiblings(t *testing.T) {
	ctx := t.Context()
	server := providerserver.NewProtocol6(NewV1("test")())()

	planCreate := func(t *testing.T, formURL string, spec tftypes.Value) *tfprotov6.PlanResourceChangeResponse {
		t.Helper()
		def := v1FormByURLForTest(t, formURL)
		resSchema := v1SchemaForTest(t, &v1Resource{def: def})
		cfg := v1RawResource(t, resSchema, map[string]tftypes.Value{
			"name": tftypes.NewValue(tftypes.String, "example"),
			"spec": spec,
		})
		prior := tftypes.NewValue(cfg.Type(), nil)
		resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         def.typeName,
			PriorState:       v1DynamicValueForTest(t, prior),
			ProposedNewState: v1DynamicValueForTest(t, cfg),
			Config:           v1DynamicValueForTest(t, cfg),
		})
		if err != nil {
			t.Fatalf("PlanResourceChange(%s): %v", def.typeName, err)
		}
		return resp
	}

	specTypeOf := func(t *testing.T, formURL string) tftypes.Object {
		t.Helper()
		def := v1FormByURLForTest(t, formURL)
		resSchema := v1SchemaForTest(t, &v1Resource{def: def})
		rootObj := resSchema.Schema.Type().TerraformType(ctx).(tftypes.Object)
		return rootObj.AttributeTypes["spec"].(tftypes.Object)
	}

	unknownRefOf := func(t tftypes.Type) tftypes.Value {
		return tftypes.NewValue(t, map[string]tftypes.Value{
			"resource_uid": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		})
	}

	// 1. WorkerDeployment
	t.Run("WorkerDeployment", func(t *testing.T) {
		specType := specTypeOf(t, edgev1.WorkerDeploymentURL)
		workerType := specType.AttributeTypes["worker"]
		versionsSetType := specType.AttributeTypes["versions"].(tftypes.Set)
		versionItemType := versionsSetType.ElementType.(tftypes.Object)
		versionRefType := versionItemType.AttributeTypes["worker_version"]

		makeItem := func(weight any) tftypes.Value {
			return tftypes.NewValue(versionItemType, map[string]tftypes.Value{
				"worker_version": unknownRefOf(versionRefType),
				"weight":         tftypes.NewValue(tftypes.Number, weight),
			})
		}

		// Bad weight sum (6000 + 3000 = 9000 != 10000) with unknown worker & version UIDs -> FAILS at plan!
		badSumSpec := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"versions": tftypes.NewValue(versionsSetType, []tftypes.Value{makeItem(6000), makeItem(3000)}),
		})
		resp := planCreate(t, edgev1.WorkerDeploymentURL, badSumSpec)
		if len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Detail, "sum to 10000") {
			t.Fatalf("bad weight sum should fail at PlanResourceChange, got diags=%v", resp.Diagnostics)
		}

		// Out-of-bounds weight (0) even with unknown sibling weight -> FAILS at plan!
		badWeightSpec := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"versions": tftypes.NewValue(versionsSetType, []tftypes.Value{makeItem(0), makeItem(tftypes.UnknownValue)}),
		})
		resp = planCreate(t, edgev1.WorkerDeploymentURL, badWeightSpec)
		if len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Detail, "1 to 10000") {
			t.Fatalf("zero weight should fail at PlanResourceChange, got diags=%v", resp.Diagnostics)
		}

		// Valid weights (5000 + 5000 = 10000) with unknown UIDs -> SUCCEEDS!
		validSpec := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"versions": tftypes.NewValue(versionsSetType, []tftypes.Value{makeItem(5000), makeItem(5000)}),
		})
		if resp := planCreate(t, edgev1.WorkerDeploymentURL, validSpec); len(resp.Diagnostics) != 0 {
			t.Fatalf("valid weights with unknown UIDs failed plan: %v", resp.Diagnostics)
		}

		// Partial unknown weights (5000 + unknown) -> SUCCEEDS (never fails on unknown)!
		unknownWeightSpec := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"versions": tftypes.NewValue(versionsSetType, []tftypes.Value{makeItem(5000), makeItem(tftypes.UnknownValue)}),
		})
		if resp := planCreate(t, edgev1.WorkerDeploymentURL, unknownWeightSpec); len(resp.Diagnostics) != 0 {
			t.Fatalf("unknown weight must not fail plan: %v", resp.Diagnostics)
		}

		// Completely unknown versions -> SUCCEEDS!
		unknownVersionsSpec := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"versions": tftypes.NewValue(versionsSetType, tftypes.UnknownValue),
		})
		if resp := planCreate(t, edgev1.WorkerDeploymentURL, unknownVersionsSpec); len(resp.Diagnostics) != 0 {
			t.Fatalf("unknown versions must not fail plan: %v", resp.Diagnostics)
		}
	})

	// 2. WorkerCronTrigger
	t.Run("WorkerCronTrigger", func(t *testing.T) {
		specType := specTypeOf(t, edgev1.WorkerCronTriggerURL)
		workerType := specType.AttributeTypes["worker"]

		bad := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker": unknownRefOf(workerType),
			"cron":   tftypes.NewValue(tftypes.String, "every five minutes"),
		})
		if resp := planCreate(t, edgev1.WorkerCronTriggerURL, bad); len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Detail, "cron") {
			t.Fatalf("invalid cron should fail at PlanResourceChange, got diags=%v", resp.Diagnostics)
		}

		good := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker": unknownRefOf(workerType),
			"cron":   tftypes.NewValue(tftypes.String, "*/5 * * * *"),
		})
		if resp := planCreate(t, edgev1.WorkerCronTriggerURL, good); len(resp.Diagnostics) != 0 {
			t.Fatalf("valid cron with unknown worker failed plan: %v", resp.Diagnostics)
		}

		unknownCron := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker": unknownRefOf(workerType),
			"cron":   tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		})
		if resp := planCreate(t, edgev1.WorkerCronTriggerURL, unknownCron); len(resp.Diagnostics) != 0 {
			t.Fatalf("unknown cron must not fail plan: %v", resp.Diagnostics)
		}
	})

	// 3. WorkerCustomDomain
	t.Run("WorkerCustomDomain", func(t *testing.T) {
		specType := specTypeOf(t, edgev1.WorkerCustomDomainURL)
		workerType := specType.AttributeTypes["worker"]

		bad := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"hostname": tftypes.NewValue(tftypes.String, "not a valid hostname!"),
		})
		if resp := planCreate(t, edgev1.WorkerCustomDomainURL, bad); len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Detail, "hostname") {
			t.Fatalf("invalid hostname should fail at PlanResourceChange, got diags=%v", resp.Diagnostics)
		}

		good := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"hostname": tftypes.NewValue(tftypes.String, "api.example.com"),
		})
		if resp := planCreate(t, edgev1.WorkerCustomDomainURL, good); len(resp.Diagnostics) != 0 {
			t.Fatalf("valid hostname with unknown worker failed plan: %v", resp.Diagnostics)
		}

		unknownHost := tftypes.NewValue(specType, map[string]tftypes.Value{
			"worker":   unknownRefOf(workerType),
			"hostname": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
		})
		if resp := planCreate(t, edgev1.WorkerCustomDomainURL, unknownHost); len(resp.Diagnostics) != 0 {
			t.Fatalf("unknown hostname must not fail plan: %v", resp.Diagnostics)
		}
	})

	// 4. AtLeastOnceQueue
	t.Run("AtLeastOnceQueue", func(t *testing.T) {
		specType := specTypeOf(t, edgev1.AtLeastOnceQueueURL)

		badRetention := tftypes.NewValue(specType, map[string]tftypes.Value{
			"message_retention_seconds": tftypes.NewValue(tftypes.Number, 10),
			"delivery_delay_seconds":    tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
		})
		if resp := planCreate(t, edgev1.AtLeastOnceQueueURL, badRetention); len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Detail, "messageRetentionSeconds") {
			t.Fatalf("invalid retention with unknown delay should fail at PlanResourceChange, got diags=%v", resp.Diagnostics)
		}

		badDelay := tftypes.NewValue(specType, map[string]tftypes.Value{
			"message_retention_seconds": tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
			"delivery_delay_seconds":    tftypes.NewValue(tftypes.Number, 99999),
		})
		if resp := planCreate(t, edgev1.AtLeastOnceQueueURL, badDelay); len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Detail, "deliveryDelaySeconds") {
			t.Fatalf("invalid delay with unknown retention should fail at PlanResourceChange, got diags=%v", resp.Diagnostics)
		}

		bothUnknown := tftypes.NewValue(specType, map[string]tftypes.Value{
			"message_retention_seconds": tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
			"delivery_delay_seconds":    tftypes.NewValue(tftypes.Number, tftypes.UnknownValue),
		})
		if resp := planCreate(t, edgev1.AtLeastOnceQueueURL, bothUnknown); len(resp.Diagnostics) != 0 {
			t.Fatalf("unknown queue bounds must not fail plan: %v", resp.Diagnostics)
		}
	})

	// 5. Container
	t.Run("Container", func(t *testing.T) {
		specType := specTypeOf(t, edgev1.ContainerURL)
		envType := specType.AttributeTypes["environment"].(tftypes.Map)
		sensType := specType.AttributeTypes["required_sensitive_vars"].(tftypes.Set)
		validImage := "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64)

		makeContainerSpec := func(image, port, health any) tftypes.Value {
			return tftypes.NewValue(specType, map[string]tftypes.Value{
				"image":             tftypes.NewValue(tftypes.String, image),
				"http_port":         tftypes.NewValue(tftypes.Number, port),
				"health_path":       tftypes.NewValue(tftypes.String, health),
				"workload_revision": tftypes.NewValue(tftypes.String, "rev-1"),
				"environment": tftypes.NewValue(envType, map[string]tftypes.Value{
					"WORKER_URL": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
				}),
				"required_sensitive_vars": tftypes.NewValue(sensType, []tftypes.Value{}),
				"outbound_internet":       tftypes.NewValue(tftypes.Bool, false),
			})
		}

		for _, tc := range []struct {
			name    string
			image   any
			port    any
			health  any
			wantErr string
		}{
			{name: "port too high", image: validImage, port: 70000, health: "/healthz", wantErr: "httpPort"},
			{name: "port zero", image: validImage, port: 0, health: "/healthz", wantErr: "httpPort"},
			{name: "unpinned image", image: "ghcr.io/example/app:latest", port: 8080, health: "/healthz", wantErr: "image"},
			{name: "relative health_path", image: validImage, port: 8080, health: "healthz", wantErr: "healthPath"},
			{name: "valid with unknown env", image: validImage, port: 8080, health: "/healthz"},
			{name: "all unknown scalars", image: tftypes.UnknownValue, port: tftypes.UnknownValue, health: tftypes.UnknownValue},
		} {
			t.Run(tc.name, func(t *testing.T) {
				resp := planCreate(t, edgev1.ContainerURL, makeContainerSpec(tc.image, tc.port, tc.health))
				if tc.wantErr == "" {
					if len(resp.Diagnostics) != 0 {
						t.Fatalf("unexpected plan diagnostics: %v", resp.Diagnostics)
					}
					return
				}
				if len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Detail, tc.wantErr) {
					t.Fatalf("expected %q error at PlanResourceChange, got diags=%v", tc.wantErr, resp.Diagnostics)
				}
			})
		}
	})
}

func TestV1ImportZeroDriftVarsJSONAndCustomDomainHostname(t *testing.T) {
	ctx := t.Context()
	const now = "2026-12-04T10:00:00Z"

	t.Run("imported WorkerVersion with jsonencode vars containing &<> and null prior nonce has zero drift", func(t *testing.T) {
		def := v1FormByURLForTest(t, edgev1.WorkerVersionURL)
		resSchema := v1SchemaForTest(t, &v1Resource{def: def})
		specMap := map[string]any{
			"worker":                map[string]any{"resourceUid": "w-1"},
			"bundle":                map[string]any{"resourceUid": "b-1"},
			"handlers":              []any{"fetch"},
			"vars":                  map[string]any{"url": "https://example.test/?a=1&b=2", "expr": "x < y && y > z", "count": 1},
			"requiredSensitiveVars": []any{"API_KEY"},
		}
		record := hostv1.Resource{
			UID: "wv-1", Name: "v1", Form: edgev1.WorkerVersionURL, Generation: 1, Phase: "idle",
			Spec: specMap, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: specMap},
			Observed: map[string]any{}, Output: map[string]any{}, LastOperation: "op-1", CreatedAt: now,
		}
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "GET /api/resources/wv-1":
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
			case "PUT /api/resources/wv-1":
				return v1HTTPResponse(http.StatusNoContent, ""), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		server := v1ProtoServerForTest(t, client, map[string]tftypes.Value{
			"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
			"runtime_input_nonce": tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA"),
		})

		priorState := tfsdk.State{Schema: resSchema.Schema, Raw: v1RawResource(t, resSchema, nil)}
		var diags diag.Diagnostics
		v1WriteResource(ctx, &priorState, def, record, &diags)
		if diags.HasError() {
			t.Fatal(diags)
		}
		// jsonv2.Marshal must not HTML-escape &, <, > so jsonencode() matches byte-for-byte after import.
		if strings.Contains(priorState.Raw.String(), `\u0026`) || strings.Contains(priorState.Raw.String(), `\u003c`) {
			t.Fatalf("vars_json HTML-escaped characters in state: %s", priorState.Raw.String())
		}

		// 1. Exact jsonencode() output after import -> literal zero diff, zero replacement, null nonce preserved!
		cfgPlan := v1PlanForTest(t, resSchema, "v1")
		specVal, err := v1StateSpec(ctx, def, specMap)
		if err != nil {
			t.Fatal(err)
		}
		if d := cfgPlan.SetAttribute(ctx, path.Root("spec"), specVal); d.HasError() {
			t.Fatal(d)
		}
		hclJSON := `{"count":1,"expr":"x < y && y > z","url":"https://example.test/?a=1&b=2"}`
		if d := cfgPlan.SetAttribute(ctx, path.Root("spec").AtName("vars_json"), v2JSONSemanticStringValue{StringValue: types.StringValue(hclJSON)}); d.HasError() {
			t.Fatal(d)
		}
		var priorAttrs, cfgAttrs map[string]tftypes.Value
		_ = priorState.Raw.As(&priorAttrs)
		_ = cfgPlan.Raw.As(&cfgAttrs)
		proposedAttrs := maps.Clone(priorAttrs)
		proposedAttrs["spec"] = cfgAttrs["spec"]
		proposed := tftypes.NewValue(priorState.Raw.Type(), proposedAttrs)

		resp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         def.typeName,
			PriorState:       v1DynamicValueForTest(t, priorState.Raw),
			ProposedNewState: v1DynamicValueForTest(t, proposed),
			Config:           v1DynamicValueForTest(t, cfgPlan.Raw),
		})
		if err != nil || len(resp.Diagnostics) != 0 || len(resp.RequiresReplace) != 0 {
			t.Fatalf("imported WorkerVersion plan failed or replaced: err=%v diags=%v replace=%v", err, resp.Diagnostics, resp.RequiresReplace)
		}
		planned, err := resp.PlannedState.Unmarshal(priorState.Raw.Type())
		if err != nil {
			t.Fatal(err)
		}
		if !planned.Equal(priorState.Raw) {
			t.Fatalf("imported WorkerVersion drifted:\nplanned: %s\nprior:   %s", planned.String(), priorState.Raw.String())
		}

		// 2. Pretty-printed semantically equivalent JSON: no RequiresReplace, ReadResource preserves authored JSON via StringSemanticEquals!
		prettyJSON := "{\n  \"count\": 1.0,\n  \"expr\": \"x < y && y > z\",\n  \"url\": \"https://example.test/?a=1&b=2\"\n}"
		prettyVal := v2JSONSemanticStringValue{StringValue: types.StringValue(prettyJSON)}
		canonicalVal := v2JSONSemanticStringValue{StringValue: types.StringValue(hclJSON)}
		if eq, eqDiags := prettyVal.StringSemanticEquals(ctx, canonicalVal); eqDiags.HasError() || !eq {
			t.Fatalf("vars_json semantic equality failed: eq=%t diags=%v", eq, eqDiags)
		}
		if d := cfgPlan.SetAttribute(ctx, path.Root("spec").AtName("vars_json"), prettyVal); d.HasError() {
			t.Fatal(d)
		}
		_ = cfgPlan.Raw.As(&cfgAttrs)
		proposedPretty := maps.Clone(priorAttrs)
		proposedPretty["spec"] = cfgAttrs["spec"]
		prettyPlanResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         def.typeName,
			PriorState:       v1DynamicValueForTest(t, priorState.Raw),
			ProposedNewState: v1DynamicValueForTest(t, tftypes.NewValue(priorState.Raw.Type(), proposedPretty)),
			Config:           v1DynamicValueForTest(t, cfgPlan.Raw),
		})
		if err != nil || len(prettyPlanResp.Diagnostics) != 0 || len(prettyPlanResp.RequiresReplace) != 0 {
			t.Fatalf("pretty vars_json should not force replacement: err=%v diags=%v replace=%v", err, prettyPlanResp.Diagnostics, prettyPlanResp.RequiresReplace)
		}
		// Refreshing state that already holds pretty JSON preserves the pretty spelling via SchemaSemanticEquality.
		prettyState := priorState
		if d := prettyState.SetAttribute(ctx, path.Root("spec").AtName("vars_json"), prettyVal); d.HasError() {
			t.Fatal(d)
		}
		readResp, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
			TypeName:     def.typeName,
			CurrentState: v1DynamicValueForTest(t, prettyState.Raw),
		})
		if err != nil || len(readResp.Diagnostics) != 0 {
			t.Fatalf("ReadResource on pretty vars_json failed: err=%v diags=%v", err, readResp.Diagnostics)
		}
		refreshed, err := readResp.NewState.Unmarshal(priorState.Raw.Type())
		if err != nil {
			t.Fatal(err)
		}
		if !refreshed.Equal(prettyState.Raw) {
			t.Fatalf("ReadResource failed to preserve semantically equal pretty vars_json:\ngot:  %s\nwant: %s", refreshed.String(), prettyState.Raw.String())
		}
	})

	t.Run("WorkerCustomDomain hostname uses semantic equality with no replacement and zero drift on refresh", func(t *testing.T) {
		def := v1FormByURLForTest(t, edgev1.WorkerCustomDomainURL)
		resSchema := v1SchemaForTest(t, &v1Resource{def: def})
		specMap := map[string]any{"worker": map[string]any{"resourceUid": "w-1"}, "hostname": "api.example.com"}
		record := hostv1.Resource{
			UID: "cd-1", Name: "api-domain", Form: edgev1.WorkerCustomDomainURL, Generation: 1, Phase: "idle",
			Spec: specMap, Confirmed: &hostv1.ConfirmedState{Generation: 1, Spec: specMap},
			Observed: map[string]any{}, Output: map[string]any{"hostname": "api.example.com", "url": "https://api.example.com/"},
			LastOperation: "op-1", CreatedAt: now,
		}
		client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.Method + " " + req.URL.Path {
			case "GET " + hostv1.DiscoveryPath:
				return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
			case "GET /api/resources/cd-1":
				return v1HTTPResponse(http.StatusOK, mustV1JSON(t, record)), nil
			case "PUT /api/resources/cd-1":
				return v1HTTPResponse(http.StatusNoContent, ""), nil
			default:
				t.Fatalf("unexpected request %s %s", req.Method, req.URL)
				return nil, nil
			}
		})}
		server := v1ProtoServerForTest(t, client, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
		})

		upperHost := v1HostnameSemanticStringValue{StringValue: types.StringValue("API.EXAMPLE.COM.")}
		lowerHost := v1HostnameSemanticStringValue{StringValue: types.StringValue("api.example.com")}
		otherHost := v1HostnameSemanticStringValue{StringValue: types.StringValue("other.example.com")}
		if eq, eqDiags := upperHost.StringSemanticEquals(ctx, lowerHost); eqDiags.HasError() || !eq {
			t.Fatalf("hostname semantic equality failed for equivalent spelling: eq=%t diags=%v", eq, eqDiags)
		}
		if eq, eqDiags := upperHost.StringSemanticEquals(ctx, otherHost); eqDiags.HasError() || eq {
			t.Fatalf("hostname semantic equality falsely matched different host: eq=%t diags=%v", eq, eqDiags)
		}

		priorState := tfsdk.State{Schema: resSchema.Schema, Raw: v1RawResource(t, resSchema, nil)}
		var diags diag.Diagnostics
		v1WriteResource(ctx, &priorState, def, record, &diags)
		if diags.HasError() {
			t.Fatal(diags)
		}

		cfgPlan := v1PlanForTest(t, resSchema, "api-domain")
		specVal, err := v1StateSpec(ctx, def, specMap)
		if err != nil {
			t.Fatal(err)
		}
		if d := cfgPlan.SetAttribute(ctx, path.Root("spec"), specVal); d.HasError() {
			t.Fatal(d)
		}
		if d := cfgPlan.SetAttribute(ctx, path.Root("spec").AtName("hostname"), upperHost); d.HasError() {
			t.Fatal(d)
		}
		var priorAttrs, cfgAttrs map[string]tftypes.Value
		_ = priorState.Raw.As(&priorAttrs)
		_ = cfgPlan.Raw.As(&cfgAttrs)
		proposedAttrs := maps.Clone(priorAttrs)
		proposedAttrs["spec"] = cfgAttrs["spec"]
		proposed := tftypes.NewValue(priorState.Raw.Type(), proposedAttrs)

		// Plan after import must NOT force replacement.
		planResp, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         def.typeName,
			PriorState:       v1DynamicValueForTest(t, priorState.Raw),
			ProposedNewState: v1DynamicValueForTest(t, proposed),
			Config:           v1DynamicValueForTest(t, cfgPlan.Raw),
		})
		if err != nil || len(planResp.Diagnostics) != 0 || len(planResp.RequiresReplace) != 0 {
			t.Fatalf("WorkerCustomDomain equivalent hostname planned replacement or error: err=%v diags=%v replace=%v", err, planResp.Diagnostics, planResp.RequiresReplace)
		}

		// Apply (204 no-op) adopts authored spelling cleanly via SchemaSemanticEquality, then Read + Plan have zero drift!
		applyResp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName:     def.typeName,
			PriorState:   v1DynamicValueForTest(t, priorState.Raw),
			PlannedState: planResp.PlannedState,
			Config:       v1DynamicValueForTest(t, cfgPlan.Raw),
		})
		if err != nil || len(applyResp.Diagnostics) != 0 {
			t.Fatalf("ApplyResourceChange failed: err=%v diags=%v", err, applyResp.Diagnostics)
		}
		readResp, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
			TypeName:     def.typeName,
			CurrentState: applyResp.NewState,
		})
		if err != nil || len(readResp.Diagnostics) != 0 {
			t.Fatalf("ReadResource after apply failed: err=%v diags=%v", err, readResp.Diagnostics)
		}
		afterApply, err := applyResp.NewState.Unmarshal(priorState.Raw.Type())
		if err != nil {
			t.Fatal(err)
		}
		afterRead, err := readResp.NewState.Unmarshal(priorState.Raw.Type())
		if err != nil {
			t.Fatal(err)
		}
		if !afterRead.Equal(afterApply) {
			t.Fatalf("ReadResource drifted from authored hostname:\nafterRead:  %s\nafterApply: %s", afterRead.String(), afterApply.String())
		}
	})
}

func TestV1FormSupportCacheDeduplicatesHTTPRequests(t *testing.T) {
	var formCalls atomic.Int32
	client := &http.Client{Transport: v1RoundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case hostv1.DiscoveryPath:
			return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
		case "/api/forms":
			formCalls.Add(1)
			return v1HTTPResponse(http.StatusOK, fmt.Sprintf(`{"items":[{"form":%q,"update":true,"privateInputs":false,"interfaces":[]}],"nextCursor":null}`, edgev1.ModuleWorkerURL)), nil
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			return v1HTTPResponse(http.StatusInternalServerError, `{}`), nil
		}
	})}
	data := v1ConfiguredDataForTest(t, client)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for range 16 {
		wg.Go(func() {
			s, err := data.getFormSupport(t.Context(), edgev1.ModuleWorkerURL)
			if err != nil || s.Form != edgev1.ModuleWorkerURL {
				errs <- fmt.Errorf("getFormSupport: %+v, %v", s, err)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if got := formCalls.Load(); got != 1 {
		t.Fatalf("GET /api/forms calls = %d, want 1", got)
	}
}

func TestV1ConfigureAllowsUnknownRuntimeInputElementsDuringPlan(t *testing.T) {
	client := &http.Client{Transport: v1RoundTripFunc(func(*http.Request) (*http.Response, error) {
		return v1HTTPResponse(http.StatusOK, v1TestDiscovery), nil
	})}
	p := NewV1WithHTTPClient("test", client)()
	server := providerserver.NewProtocol6(p)()
	providerSchema := v1ProviderSchemaForTest(t, p)

	resp, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
		Config: v1DynamicValueForTest(t, v1ProviderRawConfig(t, providerSchema.Schema, map[string]tftypes.Value{
			"endpoint":            tftypes.NewValue(tftypes.String, "https://host.example"),
			"runtime_input_nonce": tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA"),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{
					"KNOWN_KEY":   tftypes.NewValue(tftypes.String, "value"),
					"UNKNOWN_KEY": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
				},
			),
		})),
	})
	if err != nil || len(resp.Diagnostics) != 0 {
		t.Fatalf("ConfigureProvider failed with unknown runtime_inputs element: err=%v diags=%v", err, resp.Diagnostics)
	}

	// Missing nonce with an unknown element still fails fast on runtime_input_nonce!
	badResp, err := server.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{
		Config: v1DynamicValueForTest(t, v1ProviderRawConfig(t, providerSchema.Schema, map[string]tftypes.Value{
			"endpoint": tftypes.NewValue(tftypes.String, "https://host.example"),
			"runtime_inputs": tftypes.NewValue(
				tftypes.Map{ElementType: tftypes.String},
				map[string]tftypes.Value{
					"UNKNOWN_KEY": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
				},
			),
		})),
	})
	if err != nil || len(badResp.Diagnostics) == 0 || !badResp.Diagnostics[0].Attribute.Equal(tftypes.NewAttributePath().WithAttributeName("runtime_input_nonce")) {
		t.Fatalf("missing nonce with unknown runtime_inputs element: err=%v diags=%v", err, badResp.Diagnostics)
	}
}
