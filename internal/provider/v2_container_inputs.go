package provider

import (
	"bytes"
	"context"
	"errors"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
	"github.com/tako0614/terraform-provider-takoform/internal/intentv2"
	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

func (r *v2Resource) containerPrivateInputsForUpdate(ctx context.Context, record hostv2.Resource, spec map[string]any, discovery hostv2.Discovery) (*map[string]string, []string, error) {
	encoded, err := jsonv2.Marshal(record.Spec)
	if err != nil || len(record.Output) != 0 {
		return nil, nil, errors.New("the current exact Container response is invalid; no mutation was sent")
	}
	decoded, err := edgev2.Decode(edgev2.ContainerURL, encoded)
	if err != nil {
		return nil, nil, errors.New("the current exact Container spec is invalid; no mutation was sent")
	}
	previous := decoded.(*edgev2.ContainerSpec)
	declared, err := v2PrivateInputNames(spec)
	if err != nil {
		return nil, nil, err
	}
	private, names, err := r.privateInputsForUpdate(record.Space, record.Name, spec)
	if err != nil {
		return nil, nil, err
	}
	if private == nil {
		for _, name := range declared {
			if !slices.Contains(previous.RequiredSensitiveVars, name) {
				return nil, nil, errors.New("adding Container private-input names requires the full apply-time map; no mutation was sent")
			}
		}
	}
	if len(declared) != 0 {
		if !discovery.Capabilities.PrivateInputs {
			return nil, nil, errors.New("Host and exact Container Form must both advertise private-input support")
		}
		support, err := r.data.client.GetSupport(ctx, edgev2.ContainerURL)
		if err != nil || !support.Supported || !support.PrivateInputs || !slices.Contains(support.Operations, "update") {
			return nil, nil, errors.New("Host and exact Container Form must both advertise private-input support")
		}
	}
	return private, names, nil
}

func v2ContainerContinuationNamesMatch(op hostv2.Operation, names []string) bool {
	if (op.Effect != "none" && op.Effect != "partial") || op.InputRequired == nil || len(op.InputRequired.Names) == 0 {
		return false
	}
	seen := make(map[string]bool, len(op.InputRequired.Names))
	for _, name := range op.InputRequired.Names {
		if name == "" || seen[name] || !slices.Contains(names, name) {
			return false
		}
		seen[name] = true
	}
	return true
}

func v2ContainerContinuationMatches(identity v2Identity, history []intentv2.Intent) bool {
	if len(history) == 0 {
		return false
	}
	latest := history[len(history)-1]
	if latest.Form != edgev2.ContainerURL || latest.OperationUID != identity.uid || latest.OperationID == "" ||
		len(latest.PrivateInputNames) == 0 ||
		(latest.Action != intentv2.ActionCreate && latest.Action != intentv2.ActionUpdate) {
		return false
	}
	linked := latest.ID == identity.intentID && latest.OperationID == identity.operationID &&
		latest.OperationGeneration == identity.generation
	switch latest.Status {
	case intentv2.StatusAccepted, intentv2.StatusAcceptedFailed:
		return linked || v2StaleStateMatchesLatest(identity, history)
	case intentv2.StatusApplied, intentv2.StatusFailedReserved:
		// A saved continuation plan may outlive the unresolved journal entry.
		// Recover terminal evidence without an additional Update.
		return linked && identity.phase == "pending" || v2StaleStateMatchesLatest(identity, history)
	default:
		return false
	}
}

// An unresolved exact Operation with private inputs needs an explicit Apply.
// Only its computed completion fields change in an otherwise unchanged plan.
func (r *v2Resource) planContainerContinuation(ctx context.Context, state tfsdk.State, resp *resource.ModifyPlanResponse) {
	if state.Raw.IsNull() {
		return
	}
	identity, err := r.identity(ctx, state, false)
	if err != nil {
		return
	}
	history, err := r.data.store.Read(ctx, r.target(identity.space, identity.name))
	if err != nil || !v2ContainerContinuationMatches(identity, history) {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("generation"), types.Int64Unknown())...)
	for _, field := range []string{"phase", "intent_id", "operation_id"} {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(field), types.StringUnknown())...)
	}
}

func (r *v2Resource) resumeContainerOperation(ctx context.Context, identity v2Identity, accepted intentv2.Intent, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	name, space, err := r.planNameSpace(ctx, plan)
	if err != nil || name != identity.name || space != identity.space {
		diags.AddError("Container continuation target changed", "Use the original Space and name; no mutation was sent")
		return
	}
	spec, err := v2SpecFromPlan(ctx, plan, r.def)
	if err != nil {
		diags.AddError("Invalid exact Form spec", err.Error())
		return
	}
	var originalRequest any = hostv2.UpdateRequest{Spec: spec}
	if accepted.Action == intentv2.ActionCreate {
		offering, err := r.configuredOffering(ctx, plan)
		if err != nil {
			diags.AddError("Invalid Offering selection", err.Error())
			return
		}
		originalRequest = hostv2.CreateRequest{Form: r.def.form, Space: space, Name: name, Offering: offering, Spec: spec}
	}
	publicJSON, err := jsonv2.Marshal(originalRequest)
	if err != nil || !bytes.Equal(publicJSON, accepted.PublicJSON) {
		diags.AddError("Container continuation differs from retained intent", "Use the original public request and original private inputs to continue the same Operation; no mutation was sent")
		return
	}
	if _, err := r.discover(ctx); err != nil {
		diags.AddError("v2 discovery refused", err.Error())
		return
	}
	*state = tfsdk.State{Schema: plan.Schema, Raw: plan.Raw}
	op := hostv2.Operation{ID: accepted.OperationID, ResourceUID: accepted.OperationUID, Generation: accepted.OperationGeneration}
	r.writePending(ctx, state, space, name, op, accepted.ID, v2WorkerAddress{}, diags)
	if diags.HasError() {
		return
	}
	if accepted.Status == intentv2.StatusApplied || accepted.Status == intentv2.StatusFailedReserved {
		r.readCompletedOperation(ctx, accepted, state, diags)
		if accepted.Status == intentv2.StatusFailedReserved && !diags.HasError() {
			diags.AddError("v2 Operation failed with retained UID", "The original Container Operation failed. Refresh its exact state before choosing an explicit same-UID repair.")
		}
		return
	}
	r.finish(ctx, accepted, state, diags, 0, true)
}
