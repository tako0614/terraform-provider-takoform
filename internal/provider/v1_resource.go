package provider

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

var (
	_ resource.Resource                = (*v1Resource)(nil)
	_ resource.ResourceWithConfigure   = (*v1Resource)(nil)
	_ resource.ResourceWithModifyPlan  = (*v1Resource)(nil)
	_ resource.ResourceWithImportState = (*v1Resource)(nil)
)

type v1Resource struct {
	def  v1FormDef
	data *v1ProviderData
}

func (r *v1Resource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.def.typeName
}

func (r *v1Resource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*v1ProviderData)
	if !ok || data == nil || data.client == nil {
		resp.Diagnostics.AddError("Invalid Takoform v1 provider data", "The resource requires a configured Takoform v1 provider.")
		return
	}
	r.data = data
}

type v1AttributeReader interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}

func v1StringValue(ctx context.Context, data v1AttributeReader, name string, diags *diag.Diagnostics) types.String {
	var value types.String
	diags.Append(data.GetAttribute(ctx, path.Root(name), &value)...)
	return value
}

func (r *v1Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || !req.Plan.Raw.IsKnown() {
		return
	}
	plannedName := v1StringValue(ctx, req.Plan, "name", &resp.Diagnostics)
	plannedRef := v1StringValue(ctx, req.Plan, "client_reference", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plannedName.IsNull() && !plannedName.IsUnknown() && !hostv1.ValidateIdentifier(plannedName.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Invalid Takoform Resource name", "name must be 1..128 ASCII letters, digits, '.', '_', or '-' starting with an ASCII letter or digit.")
		return
	}
	if !plannedRef.IsNull() && !plannedRef.IsUnknown() && !hostv1.ValidateClientReference(plannedRef.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("client_reference"), "Invalid client_reference", "client_reference must be valid UTF-8 of at most 128 Unicode scalar values.")
		return
	}
	offeringSource := v1AttributeReader(req.Plan)
	if !req.Config.Raw.IsNull() && req.Config.Raw.IsKnown() {
		offeringSource = req.Config
	}
	cfgOfferingID := v1StringValue(ctx, offeringSource, "offering_id", &resp.Diagnostics)
	cfgOfferingRev := v1StringValue(ctx, offeringSource, "offering_revision", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !cfgOfferingRev.IsNull() && !cfgOfferingRev.IsUnknown() && cfgOfferingRev.ValueString() != "" &&
		(cfgOfferingID.IsNull() || (!cfgOfferingID.IsUnknown() && cfgOfferingID.ValueString() == "")) {
		resp.Diagnostics.AddAttributeError(path.Root("offering_revision"), "Missing offering_id", "offering_revision requires offering_id.")
		return
	}

	var plannedFields map[string]tftypes.Value
	if err := req.Plan.Raw.As(&plannedFields); err != nil {
		resp.Diagnostics.AddError("Invalid typed Form plan", err.Error())
		return
	}
	plannedSpec := plannedFields["spec"]
	var next map[string]any
	if r.def.spec != nil && plannedSpec.IsKnown() && !plannedSpec.IsNull() {
		if plannedSpec.IsFullyKnown() {
			var err error
			next, err = v1SpecFromPlan(ctx, req.Plan, r.def)
			if err != nil {
				resp.Diagnostics.AddAttributeError(path.Root("spec"), "Invalid Edge Form spec", err.Error())
				return
			}
		} else if err := v1ValidatePartialSpecFromPlan(ctx, req.Plan, r.def); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("spec"), "Invalid Edge Form spec", err.Error())
			return
		}
	}
	if edgev1.SupportsPrivateInputs(r.def.form) {
		r.modifyPrivateInputPlan(ctx, req, resp, plannedSpec)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	r.modifyAllowancePlan(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}
	if req.State.Raw.IsNull() || !req.State.Raw.IsKnown() {
		return
	}

	var priorConfirmed types.Int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("confirmed_generation"), &priorConfirmed)...)
	priorPhase := v1StringValue(ctx, req.State, "phase", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if priorConfirmed.IsNull() {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("id"))
	} else if !priorPhase.IsNull() && !priorPhase.IsUnknown() && priorPhase.ValueString() == "error" {
		v1MarkMutationOutputsUnknown(ctx, resp)
	}

	if r.def.spec == nil {
		if len(resp.RequiresReplace) == 0 && !priorConfirmed.IsNull() && (priorPhase.IsNull() || priorPhase.IsUnknown() || priorPhase.ValueString() != "error") {
			v1PreserveComputedStateIfNoOp(req.State.Raw, resp)
		}
		return
	}
	if !plannedSpec.IsKnown() {
		for _, field := range slices.Sorted(maps.Keys(r.def.spec)) {
			if edgev1.SpecFieldRequiresReplace(r.def.form, v2WireName(field)) {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root("spec"))
				break
			}
		}
		return
	}

	var priorFields map[string]tftypes.Value
	if err := req.State.Raw.As(&priorFields); err != nil {
		resp.Diagnostics.AddError("Invalid prior Edge Form spec", err.Error())
		return
	}
	priorSpec := priorFields["spec"]
	if !priorSpec.IsFullyKnown() {
		return
	}
	prior, err := v1SpecFromPlan(ctx, tfsdk.Plan{Schema: req.State.Schema, Raw: req.State.Raw}, r.def)
	if err != nil {
		resp.Diagnostics.AddError("Invalid prior Edge Form spec", err.Error())
		return
	}
	var before, after map[string]tftypes.Value
	if next == nil {
		if err := priorSpec.As(&before); err != nil {
			resp.Diagnostics.AddError("Invalid prior Edge Form spec", err.Error())
			return
		}
		if err := plannedSpec.As(&after); err != nil {
			resp.Diagnostics.AddError("Invalid typed Form plan", err.Error())
			return
		}
	}
	for _, field := range slices.Sorted(maps.Keys(r.def.spec)) {
		key := v2WireName(field)
		if !edgev1.SpecFieldRequiresReplace(r.def.form, key) {
			continue
		}
		var changed bool
		if next != nil {
			changed = !reflect.DeepEqual(prior[key], next[key])
		} else if !after[field].IsFullyKnown() {
			// An immutable field that is itself unknown or contains any unknown
			// nested attribute/element (such as spec.bundle.resource_uid when an
			// upstream WorkerBundle is being replaced) requires replacement.
			changed = true
		} else if after[field].Equal(before[field]) {
			continue
		} else {
			// Normalize the known change against prior values so equivalent
			// inputs, such as hostname spellings, preserve their identity.
			fields := maps.Clone(before)
			fields[field] = after[field]
			candidate := maps.Clone(priorFields)
			candidate["spec"] = tftypes.NewValue(priorSpec.Type(), fields)
			candidatePlan := tfsdk.Plan{Schema: req.Plan.Schema, Raw: tftypes.NewValue(req.Plan.Raw.Type(), candidate)}
			normalized, err := v1SpecFromPlan(ctx, candidatePlan, r.def)
			// A change can be incompatible with a prior value being replaced
			// elsewhere, so a hybrid validation failure cannot hide it.
			changed = err != nil || !reflect.DeepEqual(prior[key], normalized[key])
		}
		if changed {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("spec").AtName(field))
		}
	}
	if len(resp.RequiresReplace) == 0 && !priorConfirmed.IsNull() && (priorPhase.IsNull() || priorPhase.IsUnknown() || priorPhase.ValueString() != "error") {
		v1PreserveComputedStateIfNoOp(req.State.Raw, resp)
	}
}

func v1PreserveComputedStateIfNoOp(stateRaw tftypes.Value, resp *resource.ModifyPlanResponse) {
	if stateRaw.IsNull() || !stateRaw.IsKnown() || resp.Plan.Raw.IsNull() || !resp.Plan.Raw.IsKnown() {
		return
	}
	var priorFields, planFields map[string]tftypes.Value
	if stateRaw.As(&priorFields) != nil || resp.Plan.Raw.As(&planFields) != nil {
		return
	}
	if forceVal, ok := planFields["force_update"]; ok && forceVal.IsKnown() && !forceVal.IsNull() {
		var force bool
		if forceVal.As(&force) == nil && force {
			return
		}
	}
	inputAttrs := []string{
		"form",
		"name",
		"client_reference",
		"offering_id",
		"offering_revision",
		"allowance_id",
		"force_update",
		"private_input_nonce",
		"spec",
		"spec_json",
	}
	for _, key := range inputAttrs {
		planVal, hasPlan := planFields[key]
		priorVal, hasPrior := priorFields[key]
		if !hasPlan && !hasPrior {
			continue
		}
		if hasPlan != hasPrior || !planVal.IsFullyKnown() || !planVal.Equal(priorVal) {
			return
		}
	}
	computedAttrs := []string{
		"confirmed_generation",
		"generation",
		"phase",
		"observed_json",
		"output_json",
		"last_operation",
		"last_error_code",
		"last_error_message",
		"hostname",
		"url",
	}
	updated := false
	for _, key := range computedAttrs {
		priorVal, hasPrior := priorFields[key]
		planVal, hasPlan := planFields[key]
		if !hasPrior || !hasPlan || !priorVal.IsFullyKnown() || planVal.Equal(priorVal) {
			continue
		}
		planFields[key] = priorVal
		updated = true
	}
	if updated {
		resp.Plan.Raw = tftypes.NewValue(resp.Plan.Raw.Type(), planFields)
	}
}

func v1SensitiveVarsAdded(state tfsdk.State, plannedSpec tftypes.Value) bool {
	if state.Raw.IsNull() || !state.Raw.IsKnown() || !plannedSpec.IsKnown() || plannedSpec.IsNull() {
		return false
	}
	var priorFields map[string]tftypes.Value
	if state.Raw.As(&priorFields) != nil {
		return false
	}
	priorSpec := priorFields["spec"]
	if !priorSpec.IsKnown() || priorSpec.IsNull() {
		return false
	}
	var priorSpecFields, nextSpecFields map[string]tftypes.Value
	if priorSpec.As(&priorSpecFields) != nil || plannedSpec.As(&nextSpecFields) != nil {
		return false
	}
	priorRaw, okPrior := priorSpecFields["required_sensitive_vars"]
	nextRaw, okNext := nextSpecFields["required_sensitive_vars"]
	if !okPrior || !okNext || !priorRaw.IsKnown() || !nextRaw.IsKnown() {
		return false
	}
	priorSet := make(map[string]bool)
	if !priorRaw.IsNull() {
		var items []tftypes.Value
		if priorRaw.As(&items) == nil {
			for _, item := range items {
				var s string
				if item.IsKnown() && !item.IsNull() && item.As(&s) == nil {
					priorSet[s] = true
				}
			}
		}
	}
	if nextRaw.IsNull() {
		return false
	}
	var nextItems []tftypes.Value
	if nextRaw.As(&nextItems) != nil {
		return false
	}
	for _, item := range nextItems {
		if !item.IsKnown() {
			return true
		}
		var s string
		if !item.IsNull() && item.As(&s) == nil && !priorSet[s] {
			return true
		}
	}
	return false
}

func (r *v1Resource) modifyPrivateInputPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, spec tftypes.Value) {
	var fields map[string]tftypes.Value
	var names []tftypes.Value
	namesKnown := false
	if spec.IsKnown() && !spec.IsNull() && spec.As(&fields) == nil {
		if raw, ok := fields["required_sensitive_vars"]; ok && raw.IsKnown() {
			namesKnown = true
			if !raw.IsNull() {
				_ = raw.As(&names)
			}
		}
	}
	noncePath := path.Root("private_input_nonce")
	nonce := v1StringValue(ctx, req.Plan, "private_input_nonce", &resp.Diagnostics)
	configured := types.StringNull()
	if !req.Config.Raw.IsNull() && req.Config.Raw.IsKnown() {
		configured = v1StringValue(ctx, req.Config, "private_input_nonce", &resp.Diagnostics)
	}
	hasState := !req.State.Raw.IsNull() && req.State.Raw.IsKnown()
	prior := types.StringNull()
	if hasState {
		prior = v1StringValue(ctx, req.State, "private_input_nonce", &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	providerNonce := ""
	if r.data != nil {
		providerNonce = r.data.runtimeInputNonce
	}

	if namesKnown && len(names) == 0 {
		if !configured.IsNull() && !configured.IsUnknown() {
			resp.Diagnostics.AddAttributeError(noncePath, "Unexpected private_input_nonce", "private_input_nonce cannot be set when spec.required_sensitive_vars is empty.")
			return
		}
		if hasState && configured.IsNull() && nonce.IsUnknown() && !prior.IsUnknown() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, noncePath, prior)...)
		}
		return
	}

	if len(names) > 0 && r.data != nil {
		if providerNonce == "" {
			nonceChanging := hasState && !nonce.IsNull() && !nonce.IsUnknown() && !prior.IsUnknown() && !nonce.Equal(prior)
			if (!configured.IsNull() && !configured.IsUnknown()) || nonceChanging {
				resp.Diagnostics.AddAttributeError(noncePath, "Missing provider runtime_input_nonce", "Set runtime_input_nonce on the provider to match private_input_nonce before planning a private-input mutation.")
				return
			}
			if hasState && configured.IsNull() && nonce.IsUnknown() && !prior.IsUnknown() {
				nonce = prior
				resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, noncePath, nonce)...)
			}
		} else {
			if configured.IsNull() {
				// Imported resources have a null prior private_input_nonce. Do not
				// auto-populate runtime_input_nonce onto them so importing a live
				// resource never forces replacement or drift when another resource
				// uses runtime_input_nonce on the same provider.
				skipAutoPopulate := hasState && prior.IsNull() &&
					!(r.def.form == edgev1.ContainerURL && v1SensitiveVarsAdded(req.State, spec))
				if skipAutoPopulate {
					if nonce.IsUnknown() {
						nonce = types.StringNull()
						resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, noncePath, nonce)...)
					}
				} else {
					nonce = types.StringValue(providerNonce)
					resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, noncePath, nonce)...)
				}
			} else if !configured.IsUnknown() && configured.ValueString() != providerNonce {
				resp.Diagnostics.AddAttributeError(noncePath, "Private input nonce mismatch", "Use the same nonce on this Resource and its provider instance.")
				return
			}
		}
	} else if hasState && configured.IsNull() && nonce.IsUnknown() && !prior.IsUnknown() && providerNonce == "" {
		nonce = prior
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, noncePath, nonce)...)
	}

	if !hasState || nonce.IsNull() || nonce.IsUnknown() {
		return
	}
	if prior.IsUnknown() || nonce.Equal(prior) {
		return
	}
	if r.def.form == edgev1.WorkerVersionURL {
		resp.RequiresReplace = append(resp.RequiresReplace, noncePath)
		return
	}
	v1MarkMutationOutputsUnknown(ctx, resp)
}

func v1MarkMutationOutputsUnknown(ctx context.Context, resp *resource.ModifyPlanResponse) {
	for _, field := range []string{"generation", "confirmed_generation"} {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(field), types.Int64Unknown())...)
	}
	for _, field := range []string{"phase", "observed_json", "output_json", "last_operation", "last_error_code", "last_error_message"} {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(field), types.StringUnknown())...)
	}
}

func (r *v1Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *v1Resource) configured(diags *diag.Diagnostics) bool {
	if r.data == nil || r.data.client == nil {
		diags.AddError("Takoform v1 provider is unavailable", "Configure a Host endpoint and its bearer credential before using the resource.")
		return false
	}
	return true
}

func (r *v1Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	resp.State = req.State
	if !r.configured(&resp.Diagnostics) {
		return
	}
	id := v1StringValue(ctx, req.State, "id", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	record, err := r.data.client.GetResource(ctx, id.ValueString(), true)
	switch {
	case hostv1.IsNotFound(err):
		resp.State.RemoveResource(ctx)
	case err != nil:
		v1HostError(&resp.Diagnostics, "Cannot refresh Takoform Resource", err)
	default:
		r.writeCheckedResource(ctx, &resp.State, record, &resp.Diagnostics)
	}
}

func (r *v1Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	resp.State = tfsdk.State{Schema: req.Plan.Schema}
	resp.State.RemoveResource(ctx)
	if !r.configured(&resp.Diagnostics) {
		return
	}
	spec, err := v1SpecFromPlan(ctx, req.Plan, r.def)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Edge Form spec", err.Error())
		return
	}
	name := v1StringValue(ctx, req.Plan, "name", &resp.Diagnostics).ValueString()
	ref := v1StringValue(ctx, req.Plan, "client_reference", &resp.Diagnostics)
	selection := v1ReadBilling(ctx, req.Plan, &resp.Diagnostics)
	generatedReference := ref.IsNull() || ref.IsUnknown()
	if !req.Config.Raw.IsNull() && req.Config.Raw.IsKnown() {
		configured := v1StringValue(ctx, req.Config, "client_reference", &resp.Diagnostics)
		generatedReference = generatedReference || configured.IsNull()
	}
	if resp.Diagnostics.HasError() {
		return
	}
	reference := ref.ValueString()
	if generatedReference {
		reference = uuid.NewString()
	}

	support, err := r.data.getFormSupport(ctx, r.def.form)
	if err != nil {
		v1HostError(&resp.Diagnostics, "Host does not confirm support for "+r.def.form, err)
		return
	}
	settlement, err := r.resolveSettlement(ctx, selection, v1BillingBinding{})
	if err != nil {
		v1HostError(&resp.Diagnostics, "Cannot select Takoform settlement", err)
		return
	}
	inputs, err := r.privateInputs(ctx, req.Plan, spec, nil, "", true)
	if err != nil {
		resp.Diagnostics.AddError("Invalid apply-time private inputs", err.Error())
		return
	}
	if inputs != nil && !support.PrivateInputs {
		resp.Diagnostics.AddError("Form does not advertise private inputs", r.def.form)
		return
	}

	intent := hostv1.CreateResourceRequest{
		IdempotencyKey: uuid.NewString(), Form: r.def.form, Name: name, ClientReference: &reference,
		Spec: spec, PrivateInputs: inputs, Settlement: settlement,
	}
	planned := tfsdk.State{Schema: req.Plan.Schema, Raw: req.Plan.Raw}
	op, err := r.data.client.CreateResource(ctx, intent)
	if err != nil {
		if hostv1.IsNameConflict(err) {
			resp.Diagnostics.AddError("Takoform Resource name already exists", fmt.Sprintf("A Resource named %q already exists for %s. To manage it in this state, run terraform import with its exact Resource UID, or choose a different name.", name, r.def.form))
			return
		}
		if ctx.Err() == nil && hostv1.IsCreateResourceOutcomeUncertain(err) {
			// First attempt a bounded idempotent replay using the exact same
			// Idempotency-Key. The Host verifies payload parity (including
			// privateInputs and caller-supplied clientReference) before replaying.
			if replayOp, replayErr := r.replayUncertainCreate(ctx, intent, err); replayErr == nil {
				r.finishCreate(ctx, planned, intent, replayOp, false, &resp.State, &resp.Diagnostics)
				return
			} else if !hostv1.IsCreateResourceOutcomeUncertain(replayErr) && !hostv1.IsNameConflict(replayErr) {
				v1HostError(&resp.Diagnostics, "Takoform create did not return an Operation", replayErr)
				return
			} else {
				err = replayErr
			}
			// A configured reference may belong to another state. The Host also
			// cannot attest which private input values an ambiguous request retained.
			if generatedReference && inputs == nil && ctx.Err() == nil {
				recovered, recoveryErr := r.findAttemptedCreate(ctx, reference)
				if recoveryErr != nil {
					v1HostError(&resp.Diagnostics, "Cannot recover Takoform create", recoveryErr)
				} else if recovered != nil {
					r.finishCreate(ctx, planned, intent, *recovered, true, &resp.State, &resp.Diagnostics)
					return
				}
			}
		}
		if hostv1.IsNameConflict(err) {
			resp.Diagnostics.AddError("Takoform Resource name already exists", fmt.Sprintf("A Resource named %q already exists for %s. To manage it in this state, run terraform import with its exact Resource UID, or choose a different name.", name, r.def.form))
			return
		}
		v1HostError(&resp.Diagnostics, "Takoform create did not return an Operation", err)
		return
	}
	r.finishCreate(ctx, planned, intent, op, false, &resp.State, &resp.Diagnostics)
}

func (r *v1Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.State = req.State
	if !r.configured(&resp.Diagnostics) {
		return
	}
	uid := v1StringValue(ctx, req.State, "id", &resp.Diagnostics).ValueString()
	generation := v1ReadGeneration(ctx, req.State, &resp.Diagnostics)
	priorName := v1StringValue(ctx, req.State, "name", &resp.Diagnostics)
	plannedName := v1StringValue(ctx, req.Plan, "name", &resp.Diagnostics)
	priorReference := v1StringValue(ctx, req.State, "client_reference", &resp.Diagnostics)
	plannedReference := v1StringValue(ctx, req.Plan, "client_reference", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plannedName.Equal(priorName) || !plannedReference.IsNull() && !plannedReference.IsUnknown() && !plannedReference.Equal(priorReference) {
		resp.Diagnostics.AddError("Resource identity requires replacement", "The Resource name and client reference are immutable.")
		return
	}

	prior, err := v1SpecFromPlan(ctx, tfsdk.Plan{Schema: req.State.Schema, Raw: req.State.Raw}, r.def)
	if err != nil {
		resp.Diagnostics.AddError("Invalid prior Edge Form spec", err.Error())
		return
	}
	next, err := v1SpecFromPlan(ctx, req.Plan, r.def)
	if err == nil {
		err = edgev1.ValidateUpdate(r.def.form, prior, next)
	}
	if err != nil {
		resp.Diagnostics.AddError("Invalid in-place Edge Form update", err.Error())
		return
	}

	oldBilling := v1ReadBilling(ctx, req.State, &resp.Diagnostics)
	newBilling := v1UpdateBillingSelection(ctx, req, oldBilling, &resp.Diagnostics)
	var force types.Bool
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("force_update"), &force)...)
	priorNonce := ""
	nonceChanged := false
	if edgev1.SupportsPrivateInputs(r.def.form) {
		priorNonce = v1StringValue(ctx, req.State, "private_input_nonce", &resp.Diagnostics).ValueString()
		plannedNonce := v1StringValue(ctx, req.Plan, "private_input_nonce", &resp.Diagnostics)
		nonceChanged = len(v1SensitiveNames(next)) > 0 &&
			((priorNonce != "" && r.data.runtimeInputNonce != "" && r.data.runtimeInputNonce != priorNonce) ||
				!plannedNonce.IsNull() && !plannedNonce.IsUnknown() && plannedNonce.ValueString() != priorNonce)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if nonceChanged && r.def.form == edgev1.WorkerVersionURL {
		resp.Diagnostics.AddError("WorkerVersion private inputs require replacement", "Re-plan to replace the WorkerVersion before rotating its private inputs.")
		return
	}
	specChanged := !reflect.DeepEqual(prior, next)
	billingChanged := newBilling != oldBilling
	applySpec := specChanged || nonceChanged || force.ValueBool() || !billingChanged

	var inputs *map[string]string
	if applySpec {
		inputs, err = r.privateInputs(ctx, req.Plan, next, prior, priorNonce, false)
		if err != nil {
			resp.Diagnostics.AddError("Invalid apply-time private inputs", err.Error())
			return
		}
	}

	var settlement *hostv1.CreateResourceSettlement
	if billingChanged {
		settlement, err = r.resolveSettlement(ctx, newBilling, oldBilling)
		if err != nil {
			v1HostError(&resp.Diagnostics, "Cannot select Takoform settlement", err)
			return
		}
	}

	planned := tfsdk.State{Schema: req.Plan.Schema, Raw: req.Plan.Raw}
	if settlement != nil {
		desired := v1BindingFromSettlement(settlement)
		var record hostv1.Resource
		if desired != oldBilling {
			billing := hostv1.UpdateResourceBillingRequest{
				IdempotencyKey: "tf-v1-billing-" + rand.Text(), ExpectedGeneration: generation,
				AllowanceID: settlement.AllowanceID,
			}
			if desired.id != oldBilling.id || desired.revision != oldBilling.revision || settlement.AllowanceID == nil {
				billing.Offering = &settlement.Offering
			}
			record, err = r.data.client.UpdateResourceBilling(ctx, uid, billing)
		} else if !applySpec {
			record, err = r.data.client.GetResource(ctx, uid, false)
		}
		if err != nil {
			v1HostError(&resp.Diagnostics, "Cannot update Takoform Resource billing", err)
			return
		}
		if record.UID != "" {
			actual := v1BindingFromResource(record)
			candidate := resp.State
			if actual == desired && !applySpec {
				candidate = planned
				r.setAppliedNonce(ctx, &candidate, false, priorNonce, &resp.Diagnostics)
			}
			if !r.writeCheckedResource(ctx, &candidate, record, &resp.Diagnostics) {
				return
			}
			resp.State = candidate
			if actual != desired {
				resp.Diagnostics.AddError("Takoform Resource billing does not match the request", fmt.Sprintf("Requested Offering %q revision %q and Allowance %q. The Host returned Offering %q revision %q and Allowance %q at generation %d. Review the current binding and re-plan.", desired.id, desired.revision, desired.allowance, actual.id, actual.revision, actual.allowance, record.Generation))
				return
			}
			generation = record.Generation
		}
	}
	if !applySpec {
		return
	}
	record, op, err := r.updateSpec(ctx, uid, generation, next, inputs, force.ValueBool())
	failed := op != nil && op.Status == "failed"
	if err != nil || failed {
		wrote := record.UID != "" && r.writeCheckedResource(ctx, &resp.State, record, &resp.Diagnostics)
		if !wrote && failed {
			r.recordFailedOperationMetadata(ctx, &resp.State, *op, &resp.Diagnostics)
		}
		if failed {
			r.recordOperationFailure(ctx, &resp.State, *op, &resp.Diagnostics)
		}
		if err != nil {
			v1HostError(&resp.Diagnostics, "Cannot update Takoform Resource", err)
		}
		return
	}
	r.setAppliedNonce(ctx, &planned, inputs != nil && op != nil && op.Status == "succeeded", priorNonce, &resp.Diagnostics)
	if r.writeCheckedResource(ctx, &planned, record, &resp.Diagnostics) {
		resp.State = planned
	}
}

func v1ReadGeneration(ctx context.Context, state tfsdk.State, diags *diag.Diagnostics) int64 {
	var generation types.Int64
	diags.Append(state.GetAttribute(ctx, path.Root("generation"), &generation)...)
	if !diags.HasError() && generation.ValueInt64() < 1 {
		diags.AddError("Missing Takoform Resource generation", "Refresh the Resource before attempting a generation-fenced mutation.")
	}
	return generation.ValueInt64()
}

func (r *v1Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State = req.State
	if !r.configured(&resp.Diagnostics) {
		return
	}
	uid := v1StringValue(ctx, req.State, "id", &resp.Diagnostics).ValueString()
	generation := v1ReadGeneration(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	op, err := r.data.client.DeleteResource(ctx, uid, hostv1.DeleteResourceRequest{
		ExpectedGeneration: generation, IdempotencyKey: "tf-v1-delete-" + rand.Text(),
	})
	if hostv1.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		v1HostError(&resp.Diagnostics, "Cannot delete Takoform Resource", err)
		return
	}
	op, err = r.waitForOperation(ctx, op)
	if err != nil {
		record, readErr := r.data.client.GetResource(ctx, uid, false)
		if hostv1.IsNotFound(readErr) {
			resp.State.RemoveResource(ctx)
			return
		}
		if readErr == nil {
			r.writeCheckedResource(ctx, &resp.State, record, &resp.Diagnostics)
		}
		v1HostError(&resp.Diagnostics, "Cannot confirm Takoform deletion", err)
		return
	}
	if op.Status == "failed" {
		record, readErr := r.data.client.GetResource(ctx, uid, false)
		wrote := readErr == nil && r.writeCheckedResource(ctx, &resp.State, record, &resp.Diagnostics)
		if !wrote {
			r.recordFailedOperationMetadata(ctx, &resp.State, op, &resp.Diagnostics)
		}
		r.recordOperationFailure(ctx, &resp.State, op, &resp.Diagnostics)
		return
	}
	resp.State.RemoveResource(ctx)
}

func v1SensitiveNames(spec map[string]any) []any {
	names, _ := spec["requiredSensitiveVars"].([]any)
	return names
}

func v1SensitiveNamesSubset(next, confirmed []any) bool {
	if len(next) == 0 {
		return true
	}
	existing := make(map[string]bool, len(confirmed))
	for _, raw := range confirmed {
		if name, ok := raw.(string); ok {
			existing[name] = true
		}
	}
	for _, raw := range next {
		name, ok := raw.(string)
		if !ok || !existing[name] {
			return false
		}
	}
	return true
}

func (r *v1Resource) privateInputs(ctx context.Context, plan tfsdk.Plan, spec, priorSpec map[string]any, priorNonce string, create bool) (*map[string]string, error) {
	names := v1SensitiveNames(spec)
	if len(names) == 0 {
		return nil, nil
	}
	var diags diag.Diagnostics
	nonce := v1StringValue(ctx, plan, "private_input_nonce", &diags)
	if diags.HasError() {
		return nil, errors.New("cannot read private_input_nonce from the plan")
	}
	added := !v1SensitiveNamesSubset(names, v1SensitiveNames(priorSpec))
	nonceRotation := (!nonce.IsNull() && !nonce.IsUnknown() && nonce.ValueString() != priorNonce) ||
		(priorNonce != "" && r.data.runtimeInputNonce != "" && r.data.runtimeInputNonce != priorNonce)
	if !create && !added && !nonceRotation {
		return nil, nil // Omission preserves the Host's retained inputs (including subset shrinks).
	}
	if r.data.runtimeInputNonce == "" || !nonce.IsNull() && !nonce.IsUnknown() && nonce.ValueString() != r.data.runtimeInputNonce {
		return nil, errors.New("supply runtime_input_nonce and matching runtime_inputs to the same provider instance and re-plan")
	}
	if !r.data.discovery.PrivateInputs {
		return nil, errors.New("the Host does not advertise private input support")
	}
	inputs := make(map[string]string, len(names))
	for _, name := range names {
		key := name.(string) // NormalizeSpec validates the declaration.
		if value, ok := r.data.runtimeInputs[key]; ok {
			inputs[key] = value
		}
	}
	if err := edgev1.ValidatePrivateInputs(r.def.form, spec, inputs); err != nil {
		return nil, err
	}
	return &inputs, nil
}

func (r *v1Resource) writeCheckedResource(ctx context.Context, state *tfsdk.State, record hostv1.Resource, diags *diag.Diagnostics) bool {
	if record.Form != r.def.form {
		diags.AddError("Takoform Resource has a different Form", fmt.Sprintf("UID %q uses %q. This resource type requires %q.", record.UID, record.Form, r.def.form))
		return false
	}
	if record.LastError != nil {
		publicError := *record.LastError
		publicError.Message = r.redactPrivateInputValues(publicError.Message)
		record.LastError = &publicError
	}
	var projection diag.Diagnostics
	v1WriteResource(ctx, state, r.def, record, &projection)
	diags.Append(projection...)
	return !projection.HasError()
}

func v1HostError(diags *diag.Diagnostics, summary string, err error) {
	var problem *hostv1.ProblemError
	if errors.As(err, &problem) {
		detail := err.Error()
		if problem.Type != "" {
			detail = fmt.Sprintf("%s (%s)", detail, problem.Type)
		}
		if problem.OperationID != "" {
			detail = fmt.Sprintf("%s [operationId=%s]", detail, problem.OperationID)
		}
		diags.AddError(summary, detail)
		return
	}
	diags.AddError(summary, err.Error())
}
