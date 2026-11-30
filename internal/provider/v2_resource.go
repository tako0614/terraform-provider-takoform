package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
	"github.com/tako0614/terraform-provider-takoform/internal/intentv2"
	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
	"github.com/tako0614/terraform-provider-takoform/internal/privateinputsv2"
)

var _ resource.Resource = (*v2Resource)(nil)
var _ resource.ResourceWithConfigure = (*v2Resource)(nil)
var _ resource.ResourceWithImportState = (*v2Resource)(nil)
var _ resource.ResourceWithUpgradeState = (*v2Resource)(nil)
var _ resource.ResourceWithModifyPlan = (*v2Resource)(nil)

type v2Resource struct {
	def  v2FormDef
	data *v2ProviderData
}

func (r *v2Resource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = r.def.typeName
}
func (r *v2Resource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*v2ProviderData)
	if !ok {
		resp.Diagnostics.AddError("Invalid v2 provider data", "The resource received another provider lane")
		return
	}
	r.data = data
}

func (r *v2Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data == nil || req.Plan.Raw.IsNull() {
		return
	}
	r.modifyDefaultSpace(ctx, req, resp)
	if r.def.form == edgev2.ContainerURL && !resp.Diagnostics.HasError() {
		r.planContainerContinuation(ctx, req.State, resp)
	}
}

// Resolve only an omitted Resource Space from the configured provider default.
// An explicitly unknown expression must remain unknown; guessing the default
// would silently choose a different Host management scope.
func (r *v2Resource) modifyDefaultSpace(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data.space == "" {
		return
	}
	var configured types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("space"), &configured)...)
	if resp.Diagnostics.HasError() || !configured.IsNull() {
		return
	}
	if r.def.form == edgev2.WorkerCustomDomainURL && !req.State.Raw.IsNull() {
		previous, stateDiags := v2GetString(ctx, req.State, "space")
		resp.Diagnostics.Append(stateDiags...)
		if stateDiags.HasError() {
			return
		}
		if !previous.IsNull() && !previous.IsUnknown() && previous.ValueString() != r.data.space {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("space"))
		}
	}
	resp.Plan = req.Plan
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("space"), types.StringValue(r.data.space))...)
}

// Historical v0/v1 states have no exact Host API v2 identity or durable intent
// custody. The upgrader must refuse them, never infer a Form or contact a Host.
func (r *v2Resource) UpgradeState(context.Context) map[int64]resource.StateUpgrader {
	refuse := func(_ context.Context, _ resource.UpgradeStateRequest, resp *resource.UpgradeStateResponse) {
		resp.Diagnostics.AddError("Historical state cannot enter Host API v2", "State schema v0/v1 lacks the exact v2 Host root, Form URL, and intent custody. Keep it with the released v1 Provider or perform an explicit operator-controlled migration; no Host request was made.")
	}
	return map[int64]resource.StateUpgrader{0: {StateUpgrader: refuse}, 1: {StateUpgrader: refuse}}
}

func (r *v2Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if r.data == nil || r.data.store == nil {
		resp.Diagnostics.AddError("v2 provider not configured", "Configure an initialized intent store first")
		return
	}
	if !v2IDPattern.MatchString(req.ID) {
		resp.Diagnostics.AddError("Invalid import UID", "Import ID must be one exact Host Resource UID")
		return
	}
	if r.data.space == "" {
		resp.Diagnostics.AddError("Import requires Space", "Configure a default exact space to import by UID")
		return
	}
	for name, value := range map[string]string{
		"uid": req.ID, "space": r.data.space, "form_url": r.def.form, "host_api_root": r.data.hostAPIRoot, "store_id": r.data.storeID,
	} {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), types.StringValue(value))...)
	}
}

type v2Identity struct {
	name, space, uid, form, root, storeID, intentID, operationID, phase string
	generation                                                          int64
	importing                                                           bool
}

func v2GetString(ctx context.Context, state tfsdk.State, name string) (types.String, diag.Diagnostics) {
	var value types.String
	diags := state.GetAttribute(ctx, path.Root(name), &value)
	return value, diags
}

func (r *v2Resource) identity(ctx context.Context, state tfsdk.State, allowImport bool) (v2Identity, error) {
	if r.data == nil || r.data.store == nil {
		return v2Identity{}, errors.New("v2 provider not configured")
	}
	identity := v2Identity{}
	fields := map[string]*string{"name": &identity.name, "space": &identity.space, "uid": &identity.uid,
		"form_url": &identity.form, "host_api_root": &identity.root, "store_id": &identity.storeID,
		"intent_id": &identity.intentID, "operation_id": &identity.operationID, "phase": &identity.phase}
	for key, target := range fields {
		value, diags := v2GetString(ctx, state, key)
		if diags.HasError() || value.IsUnknown() {
			return v2Identity{}, fmt.Errorf("v2 state %s is malformed", key)
		}
		if !value.IsNull() {
			*target = value.ValueString()
		}
	}
	var generation types.Int64
	if diags := state.GetAttribute(ctx, path.Root("generation"), &generation); diags.HasError() || generation.IsUnknown() {
		return v2Identity{}, errors.New("v2 state generation is malformed")
	}
	if !generation.IsNull() {
		identity.generation = generation.ValueInt64()
	}
	identity.importing = allowImport && identity.uid != "" && identity.name == "" && identity.generation == 0
	if identity.form != r.def.form || identity.root != r.data.hostAPIRoot || identity.storeID != r.data.storeID ||
		!v2IDPattern.MatchString(identity.uid) || !v2IDPattern.MatchString(identity.space) ||
		(identity.name != "" && !v2IDPattern.MatchString(identity.name)) ||
		(!identity.importing && (!v2IDPattern.MatchString(identity.name) || identity.generation < 1 || identity.generation > 9007199254740991)) ||
		(identity.intentID == "") != (identity.operationID == "") ||
		identity.importing && identity.intentID != "" {
		return v2Identity{}, errors.New("v2 state identity, generation, or linkage does not match this exact Provider/Host/Form/store; no Host request was made")
	}
	if identity.intentID != "" && !v2KeyPattern.MatchString(identity.intentID) {
		return v2Identity{}, errors.New("v2 state intent linkage is malformed")
	}
	if identity.operationID != "" && !v2IDPattern.MatchString(identity.operationID) {
		return v2Identity{}, errors.New("v2 state Operation linkage is malformed")
	}
	return identity, nil
}

var v2KeyPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{15,127}$`)

func (r *v2Resource) target(space, name string) intentv2.Target {
	return intentv2.Target{HostAPI: r.data.hostAPIRoot, PrincipalScope: r.data.storeID, Space: space, Name: name}
}

func (r *v2Resource) discover(ctx context.Context) (hostv2.Discovery, error) {
	discoveryCtx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	discovery, err := r.data.client.DiscoverAtRoot(discoveryCtx, r.data.hostAPIRoot)
	if errors.Is(err, hostv2.ErrDiscoveryRootMismatch) {
		return hostv2.Discovery{}, errors.New("discovered Host API root differs from the initialized store binding; no mutation was attempted")
	}
	if err != nil {
		return hostv2.Discovery{}, errors.New("Host API v2 discovery failed; no v1 fallback or mutation was attempted")
	}
	return discovery, nil
}

func (r *v2Resource) planNameSpace(ctx context.Context, plan tfsdk.Plan) (string, string, error) {
	var name, space types.String
	if plan.GetAttribute(ctx, path.Root("name"), &name).HasError() || name.IsNull() || name.IsUnknown() || !v2IDPattern.MatchString(name.ValueString()) {
		return "", "", errors.New("name must be a known Host API v2 ID")
	}
	if plan.GetAttribute(ctx, path.Root("space"), &space).HasError() || space.IsUnknown() {
		return "", "", errors.New("space must be known")
	}
	spaceID := r.data.space
	if !space.IsNull() && space.ValueString() != "" {
		spaceID = space.ValueString()
	}
	if !v2IDPattern.MatchString(spaceID) {
		return "", "", errors.New("space must be a known Host API v2 ID")
	}
	return name.ValueString(), spaceID, nil
}

func (r *v2Resource) offering(ctx context.Context, plan tfsdk.Plan, discovery hostv2.Discovery) (*hostv2.OfferingSelection, error) {
	selection, err := r.configuredOffering(ctx, plan)
	if err != nil {
		return nil, err
	}
	if !discovery.Capabilities.Offerings {
		if selection != nil {
			return nil, errors.New("Host does not advertise Offerings; omit both offering fields")
		}
		return nil, nil
	}
	if selection == nil {
		return nil, errors.New("Host advertises Offerings; both exact offering_id and offering_revision are required")
	}
	return selection, nil
}

func (r *v2Resource) configuredOffering(ctx context.Context, plan tfsdk.Plan) (*hostv2.OfferingSelection, error) {
	var id, rev types.String
	if plan.GetAttribute(ctx, path.Root("offering_id"), &id).HasError() || plan.GetAttribute(ctx, path.Root("offering_revision"), &rev).HasError() || id.IsUnknown() || rev.IsUnknown() {
		return nil, errors.New("Offering selection must be known")
	}
	if id.IsNull() && rev.IsNull() {
		return nil, nil
	}
	if id.IsNull() || rev.IsNull() || !v2IDPattern.MatchString(id.ValueString()) || rev.ValueString() == "" {
		return nil, errors.New("both exact offering_id and offering_revision are required")
	}
	return &hostv2.OfferingSelection{ID: id.ValueString(), Revision: rev.ValueString()}, nil
}

func (r *v2Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	if r.data == nil {
		resp.Diagnostics.AddError("v2 provider not configured", "Configure the intent store first")
		return
	}
	name, space, err := r.planNameSpace(ctx, req.Plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid v2 plan", err.Error())
		return
	}
	spec, err := v2SpecFromPlan(ctx, req.Plan, r.def)
	if err != nil {
		resp.Diagnostics.AddError("Invalid exact Form spec", err.Error())
		return
	}
	target := r.target(space, name)
	history, err := r.data.store.Read(ctx, target)
	if err != nil {
		resp.Diagnostics.AddError("v2 intent store unavailable", "No mutation was sent")
		return
	}
	if len(history) > 0 && history[len(history)-1].Status != intentv2.StatusDeleteConfirmed {
		latest := history[len(history)-1]
		if latest.OperationID == "" {
			resp.Diagnostics.AddError("Unknown pre-ACK v2 outcome", "An original intent was durably claimed but no Operation ID is known. Do not create a new key, replay, or adopt by name. Reconcile with the Host/operator using the original principal and replay-window evidence.")
			return
		}
		if latest.Form != r.def.form || latest.Action != intentv2.ActionCreate {
			resp.Diagnostics.AddError("v2 name slot is occupied", "The durable store binds this Space/name to another Form or action; no mutation was sent")
			return
		}
		if latest.Status == intentv2.StatusFailedReserved {
			resp.Diagnostics.AddError("v2 failed Create retains UID", "The Host and journal retain this name and UID after failure. Recover by an explicit same-UID update or delete; do not Create again.")
			return
		}
		selection, err := r.configuredOffering(ctx, req.Plan)
		if err != nil {
			resp.Diagnostics.AddError("Invalid Offering selection", err.Error())
			return
		}
		plannedPublic, err := jsonv2.Marshal(hostv2.CreateRequest{Form: r.def.form, Space: space, Name: name, Offering: selection, Spec: spec})
		if err != nil || string(plannedPublic) != string(latest.PublicJSON) {
			resp.Diagnostics.AddError("v2 Create differs from retained intent", "The saved public request is not equal to this plan. Do not replay, synthesize a new key, or adopt the same name; reconcile the original UID first.")
			return
		}
		if _, err := r.discover(ctx); err != nil {
			resp.Diagnostics.AddError("v2 discovery refused", err.Error())
			return
		}
		if r.def.form == edgev2.WorkerCustomDomainURL || r.def.form == edgev2.ContainerURL {
			// The retained public request was just matched against this plan.
			// Keep that desired spec available to verify the resumed result.
			resp.State = tfsdk.State{Schema: req.Plan.Schema, Raw: req.Plan.Raw}
			accepted := hostv2.Operation{ID: latest.OperationID, ResourceUID: latest.OperationUID, Generation: latest.OperationGeneration}
			r.writePending(ctx, &resp.State, space, name, accepted, latest.ID, v2WorkerAddress{}, &resp.Diagnostics)
			if resp.Diagnostics.HasError() {
				return
			}
			if latest.Status == intentv2.StatusApplied {
				r.readCompletedOperation(ctx, latest, &resp.State, &resp.Diagnostics)
				return
			}
		}
		r.finish(ctx, latest, &resp.State, &resp.Diagnostics, 0, true)
		return
	}
	discovery, err := r.discover(ctx)
	if err != nil {
		resp.Diagnostics.AddError("v2 discovery refused", err.Error())
		return
	}
	support, err := r.data.client.GetSupport(ctx, r.def.form)
	if err != nil {
		detail := "The Host's exact Form support response could not be read or verified; no mutation was sent"
		var problem *hostv2.APIError
		if errors.As(err, &problem) && problem != nil &&
			(problem.Status == http.StatusUnauthorized && problem.Code == "unauthenticated" ||
				problem.Status == http.StatusForbidden && problem.Code == "forbidden") {
			detail = fmt.Sprintf("The Host returned HTTP %d (%s) while checking exact Form support. Recheck authentication and authorization; no mutation was sent", problem.Status, problem.Code)
		}
		resp.Diagnostics.AddError("v2 Form support unavailable", detail)
		return
	}
	if !support.Supported || !v2HasCRUD(support.Operations) {
		resp.Diagnostics.AddError("Exact Form is not supported", "The Host must declare complete CRUD support for this exact Form URL; no mutation was sent")
		return
	}
	offering, err := r.offering(ctx, req.Plan, discovery)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Offering selection", err.Error())
		return
	}
	private, names, err := r.privateInputs(space, name, spec, discovery, support)
	if err != nil {
		resp.Diagnostics.AddError("Private inputs unavailable", err.Error())
		return
	}
	public := hostv2.CreateRequest{Form: r.def.form, Space: space, Name: name, Offering: offering, Spec: spec}
	publicJSON, err := jsonv2.Marshal(public)
	if err != nil {
		resp.Diagnostics.AddError("Invalid public request", "The exact Form request cannot be encoded")
		return
	}
	intent, err := r.data.store.Begin(ctx, intentv2.BeginRequest{Target: target, Action: intentv2.ActionCreate, Form: r.def.form, Method: "POST", Path: "/resources", PublicJSON: publicJSON, PrivateInputNames: names, AdvertisedReplayWindowSecs: discovery.Limits.ReplayWindowSeconds})
	if err != nil {
		resp.Diagnostics.AddError("v2 name slot or intent conflict", "The durable store refused a new Create; no mutation was sent. Inspect unresolved intent, import, and same-name reservations.")
		return
	}
	public.PrivateInputs = private
	op, err := r.data.client.CreateResource(ctx, intent.Key, public)
	if err != nil {
		resp.Diagnostics.AddError("Unknown v2 Create outcome", v2UnacknowledgedMutationDetail(err, "The original key and request are held in the store, but no Operation is durably acknowledged. Stop and reconcile with the Host/operator; no automatic resend or new key is safe."))
		return
	}
	intent, err = r.data.store.RecordAccepted(ctx, intent.ID, v2Ack(op))
	if err != nil {
		resp.Diagnostics.AddError("Accepted v2 Create could not be journaled", "The Host may own a Resource. Preserve the store and reconcile the exact Operation; do not create again.")
		return
	}
	resp.State = tfsdk.State{Schema: req.Plan.Schema, Raw: req.Plan.Raw}
	r.writePending(ctx, &resp.State, space, name, op, intent.ID, v2WorkerAddress{}, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	r.finish(ctx, intent, &resp.State, &resp.Diagnostics, op.RetryAfterSeconds, true)
}

func v2UnacknowledgedMutationDetail(err error, held string) string {
	var problem *hostv2.APIError
	if errors.As(err, &problem) && problem != nil &&
		(problem.Status == http.StatusUnauthorized && problem.Code == "unauthenticated" ||
			problem.Status == http.StatusForbidden && problem.Code == "forbidden") {
		// Only bounded, validated protocol classifications are shown. Even an
		// authority refusal can conceal an earlier accepted same-key request.
		return fmt.Sprintf("The Host returned HTTP %d (%s). Recheck authentication and authorization; this response does not resolve any earlier acceptance. %s", problem.Status, problem.Code, held)
	}
	return held
}

func v2HasCRUD(operations []string) bool {
	seen := make(map[string]bool)
	for _, op := range operations {
		seen[op] = true
	}
	return seen["create"] && seen["read"] && seen["update"] && seen["delete"]
}

func (r *v2Resource) privateInputs(space, name string, spec map[string]any, discovery hostv2.Discovery, support hostv2.Support) (*map[string]string, []string, error) {
	if r.def.form != edgev2.WorkerVersionURL && r.def.form != edgev2.ContainerURL {
		return nil, nil, nil
	}
	names, err := v2PrivateInputNames(spec)
	if err != nil {
		return nil, nil, err
	}
	if len(names) != 0 && (!discovery.Capabilities.PrivateInputs || !support.PrivateInputs) {
		return nil, nil, errors.New("Host and exact Form must both advertise private-input support")
	}
	values, present, err := r.selectedPrivateInputs(space, name, names)
	if err != nil || !present && len(names) != 0 {
		return nil, nil, errors.New("the exact apply-time private-input map is unavailable; no mutation was sent")
	}
	if len(names) == 0 {
		return nil, nil, nil
	}
	return &values, names, nil
}

func v2PrivateInputNames(spec map[string]any) ([]string, error) {
	var names []string
	if raw, present := spec["requiredSensitiveVars"]; present {
		items, ok := raw.([]any)
		if !ok {
			return nil, errors.New("required sensitive input names are invalid")
		}
		names = make([]string, 0, len(items))
		for _, item := range items {
			name, ok := item.(string)
			if !ok {
				return nil, errors.New("required sensitive input names are invalid")
			}
			names = append(names, name)
		}
	}
	return names, nil
}

// Keep the established per-resource environment source for non-Runner
// callers. An explicitly selected ephemeral source never falls back to it.
func (r *v2Resource) selectedPrivateInputs(space, name string, names []string) (map[string]string, bool, error) {
	if r.data == nil || r.data.runtimeInputResource == "" {
		if r.def.form == edgev2.ContainerURL {
			if r.data == nil {
				return nil, false, nil
			}
			return privateinputsv2.LoadContainerOptional(r.data.hostAPIRoot, r.data.storeID, space, name, names)
		}
		return privateinputsv2.LoadOptional(space, name, names)
	}
	selectedForm := r.data.runtimeInputFormURL
	if selectedForm == "" {
		selectedForm = edgev2.WorkerVersionURL
	}
	if r.def.form != selectedForm || (selectedForm != edgev2.WorkerVersionURL && selectedForm != edgev2.ContainerURL) ||
		space != r.data.space || name != r.data.runtimeInputResource || len(r.data.runtimeInputs) == 0 {
		return nil, false, nil
	}
	invalid := errors.New("selected runtime inputs do not match the exact Form declaration")
	if len(r.data.runtimeInputs) != len(names) {
		return nil, false, invalid
	}
	values := make(map[string]string, len(names))
	for _, name := range names {
		value, ok := r.data.runtimeInputs[name]
		if _, duplicate := values[name]; !ok || duplicate {
			return nil, false, invalid
		}
		values[name] = value
	}
	if selectedForm == edgev2.ContainerURL && !privateinputsv2.ValidContainerValues(values) {
		return nil, false, invalid
	}
	return values, true, nil
}

func v2Ack(op hostv2.Operation) intentv2.OperationAck {
	return intentv2.OperationAck{ID: op.ID, ResourceUID: op.ResourceUID, Action: intentv2.Action(op.Action), Generation: op.Generation, Status: op.Status, Effect: op.Effect, RetainUntil: op.RetainUntil}
}

func (r *v2Resource) writePending(ctx context.Context, state *tfsdk.State, space, name string, op hostv2.Operation, intentID string, address v2WorkerAddress, diags *diag.Diagnostics) {
	if r.def.form == edgev2.WorkerEndpointURL || r.def.form == edgev2.WorkerCustomDomainURL {
		diags.Append(state.SetAttribute(ctx, path.Root("url"), address.url)...)
	}
	if r.def.form == edgev2.WorkerCustomDomainURL {
		diags.Append(state.SetAttribute(ctx, path.Root("hostname"), address.hostname)...)
	}
	for key, value := range map[string]string{"name": name, "space": space, "uid": op.ResourceUID, "form_url": r.def.form, "host_api_root": r.data.hostAPIRoot, "store_id": r.data.storeID, "intent_id": intentID, "operation_id": op.ID, "phase": "pending"} {
		diags.Append(state.SetAttribute(ctx, path.Root(key), types.StringValue(value))...)
	}
	diags.Append(state.SetAttribute(ctx, path.Root("generation"), types.Int64Value(op.Generation))...)
}

func (r *v2Resource) writeResource(ctx context.Context, state *tfsdk.State, record hostv2.Resource, intentID, operationID string, diags *diag.Diagnostics) {
	if record.Form != r.def.form || record.Space == "" || record.Name == "" {
		diags.AddError("Wrong Host Resource identity", "Host returned a different exact Form or incomplete Resource; state was not adopted")
		return
	}
	if r.def.form == edgev2.ContainerURL && len(record.Output) != 0 {
		diags.AddError("Invalid Host Container output", "The exact Form requires empty output; state was not adopted")
		return
	}
	var hostname, address string
	if r.def.form == edgev2.WorkerEndpointURL || r.def.form == edgev2.WorkerCustomDomainURL {
		form, _ := edgev2.KindForURL(r.def.form)
		var valid bool
		hostname, address, valid = v2CanonicalHTTPSAddress(record.Output)
		if !valid {
			diags.AddError("Invalid Host "+form+" output", "Expected the canonical HTTPS URL and its matching assigned hostname; state was not adopted")
			return
		}
		previous := r.readWorkerAddress(ctx, *state, diags)
		if diags.HasError() {
			return
		}
		if !previous.url.IsNull() && !previous.url.IsUnknown() && previous.url.ValueString() != address ||
			!previous.hostname.IsNull() && !previous.hostname.IsUnknown() && previous.hostname.ValueString() != hostname {
			diags.AddError("Host "+form+" address changed", "The assigned HTTPS URL is immutable for this exact Resource UID; state was not adopted")
			return
		}
	}
	specValue, err := v2StateSpec(ctx, r.def, record.Spec)
	if err != nil {
		diags.AddError("Invalid Host Resource spec", err.Error())
		return
	}
	if r.def.form == edgev2.WorkerCustomDomainURL {
		specValue, err = r.customDomainDesiredState(ctx, *state, record, hostname, specValue.(types.Object))
		if err != nil {
			diags.AddError("Invalid Host WorkerCustomDomain binding", err.Error()+"; state was not adopted")
			return
		}
	}
	for key, value := range map[string]string{"name": record.Name, "space": record.Space, "uid": record.UID, "form_url": r.def.form, "host_api_root": r.data.hostAPIRoot, "store_id": r.data.storeID, "intent_id": intentID, "operation_id": operationID, "phase": record.Phase} {
		if value == "" && (key == "intent_id" || key == "operation_id") {
			diags.Append(state.SetAttribute(ctx, path.Root(key), types.StringNull())...)
			continue
		}
		diags.Append(state.SetAttribute(ctx, path.Root(key), types.StringValue(value))...)
	}
	diags.Append(state.SetAttribute(ctx, path.Root("generation"), types.Int64Value(record.Generation))...)
	if specValue != nil {
		diags.Append(state.SetAttribute(ctx, path.Root("spec"), specValue)...)
	}
	if address != "" {
		diags.Append(state.SetAttribute(ctx, path.Root("url"), types.StringValue(address))...)
	}
	if r.def.form == edgev2.WorkerCustomDomainURL {
		diags.Append(state.SetAttribute(ctx, path.Root("hostname"), types.StringValue(hostname))...)
	}
	if record.Offering == nil {
		diags.Append(state.SetAttribute(ctx, path.Root("offering_id"), types.StringNull())...)
		diags.Append(state.SetAttribute(ctx, path.Root("offering_revision"), types.StringNull())...)
	} else {
		diags.Append(state.SetAttribute(ctx, path.Root("offering_id"), types.StringValue(record.Offering.ID))...)
		diags.Append(state.SetAttribute(ctx, path.Root("offering_revision"), types.StringValue(record.Offering.Revision))...)
	}
}

// A 410 must be a valid Host problem response, not an intermediary error.
// Either status is evidence only after the original Delete succeeded.
func v2DeletedResourceStatus(err error) (int, bool) {
	var apiErr *hostv2.APIError
	if errors.As(err, &apiErr) && (apiErr.Status == http.StatusNotFound || apiErr.Status == http.StatusGone && apiErr.Code == "gone") {
		return apiErr.Status, true
	}
	return 0, false
}

func (r *v2Resource) finish(ctx context.Context, intent intentv2.Intent, state *tfsdk.State, diags *diag.Diagnostics, initialDelay int64, applying bool) {
	if initialDelay > 0 {
		if err := v2Wait(ctx, initialDelay); err != nil {
			diags.AddError("v2 Operation still pending", "Context ended before the Host retry delay; retained intent and UID must be reconciled")
			return
		}
	}
	op, err := r.readOperation(ctx, intent)
	if err != nil {
		diags.AddError("Accepted v2 Operation unavailable or inconsistent", "The recorded Operation could not be read with its original UID, action, and generation. Reconcile it under the original principal; do not send another Resource mutation.")
		return
	}
	if r.def.form == edgev2.ContainerURL && !applying && op.Status != "succeeded" && op.Status != "failed" {
		detail := "Refresh observed the exact accepted Operation and kept its state and intent."
		if op.Status == "waiting_input" && len(intent.PrivateInputNames) != 0 {
			detail += " An explicit Apply with the original public request and private inputs can continue this Operation."
		}
		diags.AddWarning("v2 Container Operation still pending", detail)
		return
	}
	containerInputContinued := false
	for op.Status != "succeeded" && op.Status != "failed" {
		if op.Status == "waiting_input" {
			// Only the original apply-time map may continue this Operation. Never
			// generate a new intent or place its values in state/journal.
			if intent.Action == intentv2.ActionDelete || len(intent.PrivateInputNames) == 0 {
				diags.AddError("v2 Operation waits for private inputs", "The original map is unavailable; continue this exact Operation with operator assistance")
				return
			}
			if r.def.form == edgev2.ContainerURL && (containerInputContinued || !v2ContainerContinuationNamesMatch(op, intent.PrivateInputNames)) {
				diags.AddError("v2 Container private-input continuation refused", "Reconcile the exact Operation and its requested names before supplying private inputs again")
				return
			}
			values, present, err := r.selectedPrivateInputs(intent.Target.Space, intent.Target.Name, intent.PrivateInputNames)
			if err != nil || !present {
				diags.AddError("v2 original private inputs unavailable", "Continue the exact Operation only after the original apply-time map is present")
				return
			}
			if _, err := r.data.client.ContinuePrivateInputs(ctx, op, values); err != nil {
				diags.AddError("v2 private-input continuation uncertain", "Read and reconcile the same Operation; do not issue a new mutation")
				return
			}
			containerInputContinued = r.def.form == edgev2.ContainerURL
		}
		if err := v2Wait(ctx, op.RetryAfterSeconds); err != nil {
			diags.AddError("v2 Operation still pending", "Context ended before the accepted Operation settled; retained intent and UID must be reconciled")
			return
		}
		op, err = r.readOperation(ctx, intent)
		if err != nil {
			diags.AddError("Accepted v2 Operation unavailable or inconsistent", "The recorded Operation could not be read with its original UID, action, and generation. Reconcile it under the original principal; do not send another Resource mutation.")
			return
		}
	}
	var record hostv2.Resource
	observation := intentv2.ResourceObservation{Path: "/resources/" + op.ResourceUID}
	if intent.Action == intentv2.ActionDelete && op.Status == "succeeded" {
		_, err = r.data.client.ReadResource(ctx, op.ResourceUID)
		status, absent := v2DeletedResourceStatus(err)
		if !absent {
			diags.AddError("v2 Delete absence unproven", "The Host must return exact UID 404 or a valid 410 before the name slot and state can be released")
			return
		}
		observation.StatusCode = status
	} else {
		record, err = r.data.client.ReadResource(ctx, op.ResourceUID)
		if err != nil || record.Form != r.def.form || record.Space != intent.Target.Space || record.Name != intent.Target.Name || record.Generation != op.Generation || record.LastOperation != op.ID {
			diags.AddError("v2 Resource evidence mismatch", "Exact UID, Form, Space, name, and generation must match the accepted Operation; state was not adopted")
			return
		}
		observation = intentv2.ResourceObservation{Present: true, Path: "/resources/" + record.UID, StatusCode: 200, UID: record.UID, Form: record.Form, Space: record.Space, Name: record.Name, Generation: record.Generation, Phase: record.Phase}
	}
	var intentID, operationID string
	if op.Status == "failed" {
		intentID, operationID = intent.ID, op.ID
	}
	var validatedState *tfsdk.State
	if (r.def.form == edgev2.WorkerCustomDomainURL || r.def.form == edgev2.ContainerURL) && observation.Present {
		candidate := *state
		r.writeResource(ctx, &candidate, record, intentID, operationID, diags)
		if diags.HasError() {
			return
		}
		validatedState = &candidate
	}
	_, err = r.data.store.Complete(ctx, intent.ID, intentv2.CompletionEvidence{Operation: v2Ack(op), Resource: observation})
	if err != nil {
		diags.AddError("v2 completion custody refused", "The durable store rejected the exact Operation/Resource evidence; state was not advanced")
		return
	}
	if intent.Action == intentv2.ActionDelete && op.Status == "succeeded" {
		state.RemoveResource(ctx)
		return
	}
	if validatedState != nil {
		*state = *validatedState
	} else {
		r.writeResource(ctx, state, record, intentID, operationID, diags)
	}
	if op.Status == "failed" {
		if applying {
			diags.AddError("v2 Operation failed with retained UID", "The Host retains this UID/name and any known partial effects. Use an explicit update or delete on this same UID; no new Create is safe.")
		} else {
			diags.AddWarning("v2 Operation failed with retained UID", "The Host retains this UID/name and any known partial effects. Use an explicit update or delete on this same UID; no new Create is safe.")
		}
	}
}

func v2Wait(ctx context.Context, seconds int64) error {
	if seconds < 1 {
		seconds = 1
	}
	maxSeconds := int64((1<<63 - 1) / int64(time.Second))
	if seconds > maxSeconds {
		seconds = maxSeconds
	}
	timer := time.NewTimer(time.Duration(seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (r *v2Resource) readOperation(ctx context.Context, intent intentv2.Intent) (hostv2.Operation, error) {
	for {
		op, err := r.data.client.ReadOperation(ctx, intent.OperationID)
		if err == nil {
			if op.ID != intent.OperationID || op.ResourceUID != intent.OperationUID ||
				intentv2.Action(op.Action) != intent.Action || op.Generation != intent.OperationGeneration {
				return hostv2.Operation{}, errors.New("takoform v2: Operation identity differs from the accepted intent")
			}
			return op, nil
		}
		var apiErr *hostv2.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusTooManyRequests {
			return hostv2.Operation{}, err
		}
		seconds, parseErr := strconv.ParseInt(apiErr.RetryAfter, 10, 64)
		if parseErr != nil || seconds < 1 {
			return hostv2.Operation{}, err
		}
		if waitErr := v2Wait(ctx, seconds); waitErr != nil {
			return hostv2.Operation{}, waitErr
		}
	}
}
