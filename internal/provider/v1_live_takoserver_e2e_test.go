package provider

import (
	"math/big"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

// TestV1LiveTakoserverCrossRepoE2E verifies the real Go hostv1 client and NewV1
// Terraform Protocol v6 provider against a live takoform.com/v1 Takoserver HTTP
// server. Set TAKOFORM_V1_LIVE_ENDPOINT, TAKOFORM_V1_LIVE_TOKEN, and optionally
// TAKOFORM_V1_LIVE_ALLOWANCE_ID to run.
func TestV1LiveTakoserverCrossRepoE2E(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("TAKOFORM_V1_LIVE_ENDPOINT"))
	token := strings.TrimSpace(os.Getenv("TAKOFORM_V1_LIVE_TOKEN"))
	allowanceID := strings.TrimSpace(os.Getenv("TAKOFORM_V1_LIVE_ALLOWANCE_ID"))
	if endpoint == "" || token == "" {
		t.Skip("set TAKOFORM_V1_LIVE_ENDPOINT and TAKOFORM_V1_LIVE_TOKEN to run live cross-repo E2E")
	}

	ctx := t.Context()
	allowLoopback := strings.HasPrefix(endpoint, "http://127.0.0.1") || strings.HasPrefix(endpoint, "http://localhost")
	client := hostv1.New(endpoint, token, &http.Client{}, hostv1.Options{
		AllowInsecureLoopback: allowLoopback,
	})

	// 1. Discovery, /me, /forms, /offerings, /billing/summary over real HTTP.
	discovery, err := client.Discover(ctx)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if discovery.API != hostv1.APIVersion {
		t.Fatalf("Discovery.API = %q, want %q", discovery.API, hostv1.APIVersion)
	}
	me, err := client.Me(ctx)
	if err != nil || me.Principal == "" {
		t.Fatalf("Me: %+v, %v", me, err)
	}
	forms, err := client.ListAllForms(ctx)
	if err != nil || len(forms) == 0 {
		t.Fatalf("ListAllForms: %d forms, err=%v", len(forms), err)
	}
	if discovery.Settlement != nil {
		offerings, err := client.ListOfferings(ctx, "", hostv1.PageOptions{})
		if err != nil || len(offerings.Items) == 0 {
			t.Fatalf("ListOfferings: %+v, %v", offerings, err)
		}
		summary, err := client.GetBillingSummary(ctx)
		if err != nil || summary.Principal != me.Principal {
			t.Fatalf("GetBillingSummary: %+v, %v", summary, err)
		}
	}

	// 2. Configure the real Terraform Plugin Framework Protocol v6 NewV1 provider.
	p := NewV1("e2e")()
	server := providerserver.NewProtocol6(p)()
	providerSchema := v1ProviderSchemaForTest(t, p)
	dynamic := func(value tftypes.Value) *tfprotov6.DynamicValue {
		t.Helper()
		result, err := tfprotov6.NewDynamicValue(value.Type(), value)
		if err != nil {
			t.Fatal(err)
		}
		return &result
	}
	providerConfig := map[string]tftypes.Value{
		"endpoint":                tftypes.NewValue(tftypes.String, endpoint),
		"token":                   tftypes.NewValue(tftypes.String, token),
		"allow_insecure_loopback": tftypes.NewValue(tftypes.Bool, allowLoopback),
		"runtime_input_nonce":     tftypes.NewValue(tftypes.String, "AAAAAAAAAAAAAAAAAAAAAA"),
		"runtime_inputs": tftypes.NewValue(
			tftypes.Map{ElementType: tftypes.String},
			map[string]tftypes.Value{"APP_SECRET": tftypes.NewValue(tftypes.String, "top-secret-e2e-value")},
		),
	}
	if allowanceID != "" {
		providerConfig["settlement_allowance_id"] = tftypes.NewValue(tftypes.String, allowanceID)
	}
	configured, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{
		Config: dynamic(v1ProviderRawConfig(t, providerSchema.Schema, providerConfig)),
	})
	if err != nil || len(configured.Diagnostics) != 0 {
		for _, d := range configured.Diagnostics {
			t.Logf("ConfigureProvider diag: %s: %s", d.Summary, d.Detail)
		}
		t.Fatalf("ConfigureProvider: err=%v, diags=%d", err, len(configured.Diagnostics))
	}

	// Helper to plan + apply a resource change.
	logDiags := func(label string, diags []*tfprotov6.Diagnostic) {
		t.Helper()
		for _, d := range diags {
			t.Logf("%s diag [%v]: %s: %s", label, d.Severity, d.Summary, d.Detail)
		}
	}
	apply := func(typeName string, prior, cfg tftypes.Value) tftypes.Value {
		t.Helper()
		plan, err := server.PlanResourceChange(ctx, &tfprotov6.PlanResourceChangeRequest{
			TypeName:         typeName,
			PriorState:       dynamic(prior),
			ProposedNewState: dynamic(cfg),
			Config:           dynamic(cfg),
		})
		if err != nil || len(plan.Diagnostics) != 0 {
			logDiags("Plan("+typeName+")", plan.Diagnostics)
			t.Fatalf("PlanResourceChange(%s): err=%v", typeName, err)
		}
		applied, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName:     typeName,
			PriorState:   dynamic(prior),
			PlannedState: plan.PlannedState,
			Config:       dynamic(cfg),
		})
		if err != nil || len(applied.Diagnostics) != 0 {
			logDiags("Apply("+typeName+")", applied.Diagnostics)
			t.Fatalf("ApplyResourceChange(%s): err=%v", typeName, err)
		}
		state, err := applied.NewState.Unmarshal(cfg.Type())
		if err != nil {
			t.Fatalf("Unmarshal(%s): %v", typeName, err)
		}
		return state
	}
	readResource := func(typeName string, current tftypes.Value) tftypes.Value {
		t.Helper()
		got, err := server.ReadResource(ctx, &tfprotov6.ReadResourceRequest{
			TypeName:     typeName,
			CurrentState: dynamic(current),
		})
		if err != nil || len(got.Diagnostics) != 0 {
			logDiags("Read("+typeName+")", got.Diagnostics)
			t.Fatalf("ReadResource(%s): err=%v", typeName, err)
		}
		state, err := got.NewState.Unmarshal(current.Type())
		if err != nil {
			t.Fatalf("Unmarshal read(%s): %v", typeName, err)
		}
		return state
	}
	destroy := func(typeName string, current tftypes.Value) {
		t.Helper()
		nullVal := tftypes.NewValue(current.Type(), nil)
		applied, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
			TypeName:     typeName,
			PriorState:   dynamic(current),
			PlannedState: dynamic(nullVal),
			Config:       dynamic(nullVal),
		})
		if err != nil || len(applied.Diagnostics) != 0 {
			logDiags("Delete("+typeName+")", applied.Diagnostics)
			t.Fatalf("Delete(%s): err=%v", typeName, err)
		}
	}
	fieldString := func(val tftypes.Value, name string) string {
		t.Helper()
		var attrs map[string]tftypes.Value
		if err := val.As(&attrs); err != nil {
			t.Fatal(err)
		}
		var out string
		if err := attrs[name].As(&out); err != nil {
			t.Fatalf("field %s: %v", name, err)
		}
		return out
	}
	fieldInt64 := func(t *testing.T, val tftypes.Value, name string) int64 {
		t.Helper()
		var attrs map[string]tftypes.Value
		if err := val.As(&attrs); err != nil {
			t.Fatal(err)
		}
		var out *big.Float
		if err := attrs[name].As(&out); err != nil {
			t.Fatalf("field %s: %v", name, err)
		}
		got, _ := out.Int64()
		return got
	}
	defFor := func(formURL string) v1FormDef {
		t.Helper()
		i := slices.IndexFunc(v1Forms, func(d v1FormDef) bool { return d.form == formURL })
		if i < 0 {
			t.Fatalf("missing form %s", formURL)
		}
		return v1Forms[i]
	}

	// 3. Free Offering: ModuleWorker Create -> Read (?refresh=true) -> Safe No-Op Update (204) -> Delete.
	t.Run("ModuleWorker_Free_CRUD_NoOp204", func(t *testing.T) {
		def := defFor(edgev1.ModuleWorkerURL)
		schema := v1SchemaForTest(t, &v1Resource{def: def})
		cfg := v1PlanForTest(t, schema, "e2e-worker").Raw
		nullPrior := tftypes.NewValue(cfg.Type(), nil)

		created := apply(def.typeName, nullPrior, cfg)
		if uid := fieldString(created, "id"); uid == "" {
			t.Fatal("created ModuleWorker missing uid")
		}
		if gen := fieldInt64(t, created, "generation"); gen != 1 {
			t.Fatalf("generation = %d, want 1", gen)
		}
		refreshed := readResource(def.typeName, created)
		if gen := fieldInt64(t, refreshed, "confirmed_generation"); gen != 1 {
			t.Fatalf("confirmed_generation = %d, want 1", gen)
		}
		// Safe no-op update must leave generation at 1 via 204 No Content.
		noop := apply(def.typeName, refreshed, cfg)
		if gen := fieldInt64(t, noop, "generation"); gen != 1 {
			t.Fatalf("no-op update changed generation to %d, want 1", gen)
		}
		destroy(def.typeName, noop)
	})

	// 4. Paid Metered Offering: EdgeKVNamespace Create (USD Allowance) -> Read -> Delete.
	if allowanceID != "" {
		t.Run("EdgeKVNamespace_Paid_Metered_CRUD", func(t *testing.T) {
			def := defFor(edgev1.EdgeKVNamespaceURL)
			schema := v1SchemaForTest(t, &v1Resource{def: def})
			cfg := v1PlanForTest(t, schema, "e2e-paid-kv").Raw
			nullPrior := tftypes.NewValue(cfg.Type(), nil)

			created := apply(def.typeName, nullPrior, cfg)
			if gotAllowance := fieldString(created, "allowance_id"); gotAllowance != allowanceID {
				t.Fatalf("allowance_id = %q, want %q", gotAllowance, allowanceID)
			}
			refreshed := readResource(def.typeName, created)
			if !strings.Contains(fieldString(refreshed, "observed_json"), `"namespaceExists":true`) {
				t.Fatalf("unexpected KV observed_json: %s", fieldString(refreshed, "observed_json"))
			}
			destroy(def.typeName, refreshed)
		})
	}

	// 5. Mutable Resource: AtLeastOnceQueue Create -> Mutating Update (202, Expected-Generation) -> Read -> Delete.
	t.Run("AtLeastOnceQueue_Mutable_Update", func(t *testing.T) {
		def := defFor(edgev1.AtLeastOnceQueueURL)
		schema := v1SchemaForTest(t, &v1Resource{def: def})
		plan1 := v1PlanForTest(t, schema, "e2e-queue")
		spec1, err := v1StateSpec(ctx, def, map[string]any{"deliveryDelaySeconds": 0, "messageRetentionSeconds": 3600})
		if err != nil {
			t.Fatal(err)
		}
		if d := plan1.SetAttribute(ctx, path.Root("spec"), spec1); d.HasError() {
			t.Fatal(d)
		}
		nullPrior := tftypes.NewValue(plan1.Raw.Type(), nil)
		created := apply(def.typeName, nullPrior, plan1.Raw)
		if gen := fieldInt64(t, created, "generation"); gen != 1 {
			t.Fatalf("queue create generation = %d, want 1", gen)
		}

		plan2 := v1PlanForTest(t, schema, "e2e-queue")
		spec2, err := v1StateSpec(ctx, def, map[string]any{"deliveryDelaySeconds": 30, "messageRetentionSeconds": 7200})
		if err != nil {
			t.Fatal(err)
		}
		if d := plan2.SetAttribute(ctx, path.Root("spec"), spec2); d.HasError() {
			t.Fatal(d)
		}
		updated := apply(def.typeName, created, plan2.Raw)
		if gen := fieldInt64(t, updated, "generation"); gen != 2 {
			t.Fatalf("queue update generation = %d, want 2", gen)
		}
		if cgen := fieldInt64(t, updated, "confirmed_generation"); cgen != 2 {
			t.Fatalf("queue confirmed_generation = %d, want 2", cgen)
		}
		refreshed := readResource(def.typeName, updated)
		destroy(def.typeName, refreshed)
	})

	// 6. Container with privateInputs: secrets NEVER enter Terraform state; update works cleanly; delete cleans up.
	t.Run("Container_PrivateInputs_CRUD", func(t *testing.T) {
		def := defFor(edgev1.ContainerURL)
		schema := v1SchemaForTest(t, &v1Resource{def: def})
		baseSpec := map[string]any{
			"image":                 "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64),
			"httpPort":              8080,
			"healthPath":            "/healthz",
			"workloadRevision":      "rev-1",
			"environment":           map[string]any{"LOG_LEVEL": "info"},
			"requiredSensitiveVars": []any{"APP_SECRET"},
			"outboundInternet":      false,
		}
		plan1 := v1PlanForTest(t, schema, "e2e-container")
		spec1, err := v1StateSpec(ctx, def, baseSpec)
		if err != nil {
			t.Fatal(err)
		}
		if d := plan1.SetAttribute(ctx, path.Root("spec"), spec1); d.HasError() {
			t.Fatal(d)
		}
		nullPrior := tftypes.NewValue(plan1.Raw.Type(), nil)
		created := apply(def.typeName, nullPrior, plan1.Raw)
		if strings.Contains(created.String(), "top-secret-e2e-value") {
			t.Fatal("private input leaked into Terraform state")
		}
		refreshed := readResource(def.typeName, created)
		if strings.Contains(refreshed.String(), "top-secret-e2e-value") {
			t.Fatal("private input leaked into refreshed Terraform state")
		}
		// Update workloadRevision without changing secrets -> succeeds cleanly!
		baseSpec["workloadRevision"] = "rev-2"
		plan2 := v1PlanForTest(t, schema, "e2e-container")
		spec2, err := v1StateSpec(ctx, def, baseSpec)
		if err != nil {
			t.Fatal(err)
		}
		if d := plan2.SetAttribute(ctx, path.Root("spec"), spec2); d.HasError() {
			t.Fatal(d)
		}
		updated := apply(def.typeName, refreshed, plan2.Raw)
		if gen := fieldInt64(t, updated, "generation"); gen != 2 {
			t.Fatalf("container update generation = %d, want 2", gen)
		}
		destroy(def.typeName, updated)
	})
}
