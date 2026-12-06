package provider

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

const v1GenericResourceTypeName = "takoform_resource"

var (
	_ resource.Resource                = (*v1GenericResource)(nil)
	_ resource.ResourceWithConfigure   = (*v1GenericResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*v1GenericResource)(nil)
	_ resource.ResourceWithImportState = (*v1GenericResource)(nil)

	_ basetypes.StringTypable                    = v1SpecJSONSemanticStringType{}
	_ basetypes.StringValuableWithSemanticEquals = v1SpecJSONSemanticStringValue{}
	_ planmodifier.String                        = v1SpecJSONSemanticPlanModifier{}
	_ validator.String                           = v1ExactFormURLValidator{}
	_ validator.String                           = v1ResourceNameValidator{}
	_ validator.String                           = v1ClientReferenceValidator{}
	_ validator.String                           = v1SpecJSONValidator{}
)

// newV1GenericResource constructs the generic Takoform v1 Resource capable of
// managing any exact Takoform v1 Form advertised by the configured Host.
func newV1GenericResource() resource.Resource {
	return &v1GenericResource{}
}

type v1GenericResource struct {
	data *v1ProviderData
}

// v1SpecJSONSemanticStringType preserves the caller's authored JSON formatting
// while comparing spec_json by strict JSON semantics (ignoring key order and
// whitespace, with lossless exact JSON number equality).
type v1SpecJSONSemanticStringType struct{ basetypes.StringType }

func (t v1SpecJSONSemanticStringType) Equal(other attr.Type) bool {
	otherType, ok := other.(v1SpecJSONSemanticStringType)
	return ok && t.StringType.Equal(otherType.StringType)
}

func (v1SpecJSONSemanticStringType) String() string { return "v1SpecJSONSemanticStringType" }

func (t v1SpecJSONSemanticStringType) ValueFromString(_ context.Context, value basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return v1SpecJSONSemanticStringValue{StringValue: value}, nil
}

func (t v1SpecJSONSemanticStringType) ValueFromTerraform(ctx context.Context, value tftypes.Value) (attr.Value, error) {
	base, err := t.StringType.ValueFromTerraform(ctx, value)
	if err != nil {
		return nil, err
	}
	stringValue, ok := base.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected Terraform value type %T; want basetypes.StringValue", base)
	}
	converted, diags := t.ValueFromString(ctx, stringValue)
	if diags.HasError() {
		return nil, fmt.Errorf("unexpected error converting StringValue to semantic spec_json string: %v", diags)
	}
	return converted, nil
}

func (v1SpecJSONSemanticStringType) ValueType(context.Context) attr.Value {
	return v1SpecJSONSemanticStringValue{}
}

type v1SpecJSONSemanticStringValue struct{ basetypes.StringValue }

func (v v1SpecJSONSemanticStringValue) Equal(other attr.Value) bool {
	otherValue, ok := other.(v1SpecJSONSemanticStringValue)
	return ok && v.StringValue.Equal(otherValue.StringValue)
}

func (v v1SpecJSONSemanticStringValue) Type(context.Context) attr.Type {
	return v1SpecJSONSemanticStringType{}
}

func (v v1SpecJSONSemanticStringValue) StringSemanticEquals(_ context.Context, other basetypes.StringValuable) (bool, diag.Diagnostics) {
	otherValue, ok := other.(v1SpecJSONSemanticStringValue)
	if !ok {
		var diags diag.Diagnostics
		diags.AddError("Invalid spec_json comparison", "Terraform supplied an unexpected value type for spec_json comparison.")
		return false, diags
	}
	if v.IsNull() || v.IsUnknown() || otherValue.IsNull() || otherValue.IsUnknown() {
		return v.IsNull() && otherValue.IsNull() || v.IsUnknown() && otherValue.IsUnknown(), nil
	}
	left, err := decodeV1SpecJSON(v.ValueString())
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Invalid spec_json", err.Error())
		return false, diags
	}
	right, err := decodeV1SpecJSON(otherValue.ValueString())
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Invalid spec_json", err.Error())
		return false, diags
	}
	return equalV2JSON(left, right), nil
}

type v1SpecJSONSemanticPlanModifier struct{}

func (v1SpecJSONSemanticPlanModifier) Description(context.Context) string {
	return "Preserve prior state value when planned spec_json is semantically equal JSON."
}

func (v1SpecJSONSemanticPlanModifier) MarkdownDescription(ctx context.Context) string {
	return v1SpecJSONSemanticPlanModifier{}.Description(ctx)
}

func (v1SpecJSONSemanticPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	left, err := decodeV1SpecJSON(req.StateValue.ValueString())
	if err != nil {
		return
	}
	right, err := decodeV1SpecJSON(req.PlanValue.ValueString())
	if err != nil {
		return
	}
	if equalV2JSON(left, right) {
		resp.PlanValue = req.StateValue
	}
}

type v1ExactFormURLValidator struct{}

func (v1ExactFormURLValidator) Description(context.Context) string {
	return "must be an exact Takoform v1 Form HTTPS URL with a path and no query, fragment, userinfo, or dot segments"
}

func (v v1ExactFormURLValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v1ExactFormURLValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := hostv1.ValidateExactURL(req.ConfigValue.ValueString(), false); err != nil {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Takoform Form URL",
			"form must be an exact Takoform v1 HTTPS Form URL with a path and no query, fragment, userinfo, or dot segments (for example https://forms.example/forms/PostgresDatabase/1.0.0/).",
		)
	}
}

type v1ResourceNameValidator struct{}

func (v1ResourceNameValidator) Description(context.Context) string {
	return "must be 1..128 ASCII letters, digits, '.', '_', or '-' starting with an ASCII letter or digit"
}

func (v v1ResourceNameValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v1ResourceNameValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !hostv1.ValidateIdentifier(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid Takoform Resource name",
			"name must be 1..128 ASCII letters, digits, '.', '_', or '-' starting with an ASCII letter or digit.",
		)
	}
}

type v1ClientReferenceValidator struct{}

func (v1ClientReferenceValidator) Description(context.Context) string {
	return "must be valid UTF-8 of at most 128 Unicode scalar values"
}

func (v v1ClientReferenceValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v1ClientReferenceValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !hostv1.ValidateClientReference(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddAttributeError(
			req.Path,
			"Invalid client_reference",
			"client_reference must be valid UTF-8 of at most 128 Unicode scalar values.",
		)
	}
}

type v1SpecJSONValidator struct{}

func (v1SpecJSONValidator) Description(context.Context) string {
	return "must be a strict JSON object ({...}) with unique keys"
}

func (v v1SpecJSONValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v1SpecJSONValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := decodeV1SpecJSON(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid spec_json", err.Error())
	}
}

func decodeV1SpecJSON(raw string) (map[string]any, error) {
	value, err := jsonv2.Decode([]byte(raw))
	if err != nil {
		return nil, errors.New("spec_json must be strict JSON with valid UTF-8, paired Unicode surrogates, and no duplicate object keys")
	}
	obj, ok := value.(map[string]any)
	if !ok || obj == nil {
		return nil, errors.New("spec_json must be a JSON object ({...})")
	}
	return obj, nil
}

func v1GenericSpecJSONValue(ctx context.Context, reader v1AttributeReader, diags *diag.Diagnostics) v1SpecJSONSemanticStringValue {
	var value v1SpecJSONSemanticStringValue
	diags.Append(reader.GetAttribute(ctx, path.Root("spec_json"), &value)...)
	return value
}

func (r *v1GenericResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = v1GenericResourceTypeName
}

func (r *v1GenericResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Version:     v1SchemaVersion,
		Description: "Manages any Takoform v1 (takoform.com/v1) Resource identified by its exact Form URL on the configured Host, supporting third-party Forms, Settlement, apply-time privateInputs, and native multi-provider composition.",
		Attributes: map[string]schema.Attribute{
			"form": schema.StringAttribute{
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{v1ExactFormURLValidator{}},
				Description:   "Exact Takoform v1 Form HTTPS URL (for example https://db.forms.example/forms/PostgresDatabase/1.0.0/) supported by the configured Host. Changing this forces replacement.",
			},
			"name": schema.StringAttribute{
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:    []validator.String{v1ResourceNameValidator{}},
				Description:   "Portable Takoform Resource name (1..128 ASCII letters, digits, '.', '_', or '-', starting with an ASCII letter or digit). Changing this forces replacement.",
			},
			"spec_json": schema.StringAttribute{
				CustomType:    v1SpecJSONSemanticStringType{},
				Optional:      true,
				Computed:      true,
				Default:       stringdefault.StaticString("{}"),
				PlanModifiers: []planmodifier.String{v1SpecJSONSemanticPlanModifier{}},
				Validators:    []validator.String{v1SpecJSONValidator{}},
				Description:   "Strict JSON object encoding the Form's public desired spec (default \"{}\"; compared semantically ignoring key order and whitespace). Never place secrets here; use private_input_nonce with provider runtime_inputs instead.",
			},
			"private_input_nonce": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional execution-owner nonce matching provider runtime_input_nonce to trigger apply-time privateInputs delivery or rotation for Forms that advertise privateInputs support; never sent in spec and secret values never enter state.",
			},
			"client_reference": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplaceIfConfigured()},
				Validators:    []validator.String{v1ClientReferenceValidator{}},
				Description:   "Optional caller-supplied correlation identifier (UTF-8, at most 128 Unicode scalar values). Generated automatically as a UUID when omitted for create crash recovery. Changing a configured value forces replacement.",
			},
			"offering_id": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional Settlement Offering ID (settlement.offering.id). Auto-selected when the Host advertises exactly one active Offering for this Form. Updated in place.",
			},
			"offering_revision": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional Settlement Offering revision (settlement.offering.revision). Requires offering_id. Updated in place.",
			},
			"allowance_id": schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Optional Settlement Allowance ID (settlement.allowanceId). Defaults to provider settlement_allowance_id (TAKOFORM_ALLOWANCE_ID) for paid (metered or included) Offerings. Omit for free Offerings (the provider never injects a default Allowance for free Offerings, and Hosts reject non-null allowanceId on free Offerings). Updated in place.",
			},
			"force_update": schema.BoolAttribute{
				Optional:    true,
				Description: "When true, sends force: true on update to request Host reconciliation even without a spec_json change.",
			},
			"id": schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
				Description:   "Immutable Host-issued Resource UID. Pass this value to dependent resources and use it for terraform/tofu import.",
			},
			"generation": schema.Int64Attribute{
				Computed:    true,
				Description: "Current desired-state generation counter on the Host, used for generation-fenced updates and deletes.",
			},
			"confirmed_generation": schema.Int64Attribute{
				Computed:    true,
				Description: "Latest Host-confirmed desired-state generation, or null if initial creation has not yet been confirmed.",
			},
			"phase": schema.StringAttribute{
				Computed:    true,
				Description: "Current Host lifecycle phase of the Resource (for example pending, idle, or error).",
			},
			"observed_json": schema.StringAttribute{
				Computed:    true,
				Description: "Strict JSON encoding of the Host's observed state object for this Resource.",
			},
			"output_json": schema.StringAttribute{
				Computed:    true,
				Description: "Strict JSON encoding of the Host's output object for this Resource. Decode with jsondecode() to pass outputs to other Resources or Providers.",
			},
			"last_operation": schema.StringAttribute{
				Computed:    true,
				Description: "Identifier of the most recent Host Operation executed for this Resource.",
			},
			"last_error_code": schema.StringAttribute{
				Computed:    true,
				Description: "Machine-readable error code from the Host's lastError object, or null when no error is recorded.",
			},
			"last_error_message": schema.StringAttribute{
				Computed:    true,
				Description: "Redacted human-readable error message from the Host's lastError object, or null when no error is recorded.",
			},
		},
	}
}

func (r *v1GenericResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *v1GenericResource) configured(diags *diag.Diagnostics) bool {
	if r.data == nil || r.data.client == nil {
		diags.AddError("Takoform v1 provider is unavailable", "Configure a Host endpoint and its bearer credential before using the resource.")
		return false
	}
	return true
}

func (r *v1GenericResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func (r *v1GenericResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || !req.Plan.Raw.IsKnown() {
		return
	}
	plannedForm := v1StringValue(ctx, req.Plan, "form", &resp.Diagnostics)
	plannedName := v1StringValue(ctx, req.Plan, "name", &resp.Diagnostics)
	plannedRef := v1StringValue(ctx, req.Plan, "client_reference", &resp.Diagnostics)
	plannedSpecJSON := v1GenericSpecJSONValue(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plannedForm.IsNull() && !plannedForm.IsUnknown() {
		if err := hostv1.ValidateExactURL(plannedForm.ValueString(), false); err != nil {
			resp.Diagnostics.AddAttributeError(
				path.Root("form"),
				"Invalid Takoform Form URL",
				"form must be an exact Takoform v1 HTTPS Form URL with a path and no query, fragment, userinfo, or dot segments.",
			)
			return
		}
	}
	if !plannedName.IsNull() && !plannedName.IsUnknown() && !hostv1.ValidateIdentifier(plannedName.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Invalid Takoform Resource name", "name must be 1..128 ASCII letters, digits, '.', '_', or '-' starting with an ASCII letter or digit.")
		return
	}
	if !plannedRef.IsNull() && !plannedRef.IsUnknown() && !hostv1.ValidateClientReference(plannedRef.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("client_reference"), "Invalid client_reference", "client_reference must be valid UTF-8 of at most 128 Unicode scalar values.")
		return
	}
	var nextSpec map[string]any
	if !plannedSpecJSON.IsNull() && !plannedSpecJSON.IsUnknown() {
		var err error
		nextSpec, err = decodeV1SpecJSON(plannedSpecJSON.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("spec_json"), "Invalid spec_json", err.Error())
			return
		}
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

	hasState := !req.State.Raw.IsNull() && req.State.Raw.IsKnown()
	nonceChanging := r.modifyPrivateInputPlan(ctx, req, resp, hasState)
	if resp.Diagnostics.HasError() {
		return
	}
	if !hasState {
		return
	}

	priorForm := v1StringValue(ctx, req.State, "form", &resp.Diagnostics)
	var priorConfirmed types.Int64
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("confirmed_generation"), &priorConfirmed)...)
	priorPhase := v1StringValue(ctx, req.State, "phase", &resp.Diagnostics)
	priorSpecJSON := v1GenericSpecJSONValue(ctx, req.State, &resp.Diagnostics)
	var force types.Bool
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("force_update"), &force)...)
	if resp.Diagnostics.HasError() {
		return
	}

	sameForm := !plannedForm.IsUnknown() && !priorForm.IsUnknown() && plannedForm.Equal(priorForm)
	if sameForm && !priorForm.IsNull() {
		v1ModifyAllowancePlan(ctx, r.data, priorForm.ValueString(), req, resp)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if priorConfirmed.IsNull() {
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("id"))
	} else if !priorPhase.IsNull() && !priorPhase.IsUnknown() && priorPhase.ValueString() == "error" {
		v1MarkMutationOutputsUnknown(ctx, resp)
	}

	specUnknown := plannedSpecJSON.IsUnknown()
	specChanged := specUnknown
	if !specUnknown {
		if !plannedSpecJSON.IsNull() && !priorSpecJSON.IsNull() && !priorSpecJSON.IsUnknown() {
			priorSpec, priorErr := decodeV1SpecJSON(priorSpecJSON.ValueString())
			if priorErr == nil && nextSpec != nil && equalV2JSON(priorSpec, nextSpec) {
				specChanged = false
				if !plannedSpecJSON.Equal(priorSpecJSON) {
					resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("spec_json"), priorSpecJSON)...)
				}
			} else {
				specChanged = true
			}
		} else {
			specChanged = !plannedSpecJSON.Equal(priorSpecJSON)
		}
	}
	if specChanged || force.ValueBool() {
		v1MarkMutationOutputsUnknown(ctx, resp)
	}

	if sameForm && !priorForm.IsNull() && r.data != nil && (specChanged || nonceChanging) {
		if support, err := r.data.getFormSupport(ctx, priorForm.ValueString()); err == nil && !support.Update {
			if specChanged {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root("spec_json"))
			}
			if nonceChanging {
				resp.RequiresReplace = append(resp.RequiresReplace, path.Root("private_input_nonce"))
			}
		}
	}

	if len(resp.RequiresReplace) == 0 && !priorConfirmed.IsNull() && (priorPhase.IsNull() || priorPhase.IsUnknown() || priorPhase.ValueString() != "error") {
		v1PreserveComputedStateIfNoOp(req.State.Raw, resp)
	}
}

func (r *v1GenericResource) modifyPrivateInputPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse, hasState bool) bool {
	noncePath := path.Root("private_input_nonce")
	nonce := v1StringValue(ctx, resp.Plan, "private_input_nonce", &resp.Diagnostics)
	configured := types.StringNull()
	if !req.Config.Raw.IsNull() && req.Config.Raw.IsKnown() {
		configured = v1StringValue(ctx, req.Config, "private_input_nonce", &resp.Diagnostics)
	}
	prior := types.StringNull()
	if hasState {
		prior = v1StringValue(ctx, req.State, "private_input_nonce", &resp.Diagnostics)
	}
	if resp.Diagnostics.HasError() {
		return false
	}

	providerNonce := ""
	if r.data != nil {
		providerNonce = r.data.runtimeInputNonce
	}

	if configured.IsNull() {
		if !hasState {
			if nonce.IsUnknown() {
				nonce = types.StringNull()
				resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, noncePath, nonce)...)
			}
			return false
		}
		if nonce.IsUnknown() && !prior.IsUnknown() {
			nonce = prior
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, noncePath, nonce)...)
		}
	} else if !configured.IsUnknown() {
		if configured.ValueString() == "" {
			resp.Diagnostics.AddAttributeError(noncePath, "Invalid private_input_nonce", "private_input_nonce must not be empty; omit it when not delivering private inputs.")
			return false
		}
		if r.data != nil {
			if providerNonce == "" {
				resp.Diagnostics.AddAttributeError(noncePath, "Missing provider runtime_input_nonce", "Set runtime_input_nonce on the provider to match private_input_nonce before planning a private-input mutation.")
				return false
			}
			if configured.ValueString() != providerNonce {
				resp.Diagnostics.AddAttributeError(noncePath, "Private input nonce mismatch", "Use the same nonce on this Resource and its provider instance.")
				return false
			}
		}
	}

	if !hasState {
		return false
	}
	changing := nonce.IsUnknown() || (!prior.IsUnknown() && !nonce.Equal(prior))
	if changing {
		v1MarkMutationOutputsUnknown(ctx, resp)
	}
	return changing
}

func (r *v1GenericResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	resp.State = req.State
	if !r.configured(&resp.Diagnostics) {
		return
	}
	id := v1StringValue(ctx, req.State, "id", &resp.Diagnostics)
	priorForm := v1StringValue(ctx, req.State, "form", &resp.Diagnostics)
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
		r.writeCheckedResource(ctx, &resp.State, priorForm.ValueString(), record, &resp.Diagnostics)
	}
}

func (r *v1GenericResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	resp.State = tfsdk.State{Schema: req.Plan.Schema}
	resp.State.RemoveResource(ctx)
	if !r.configured(&resp.Diagnostics) {
		return
	}
	formURL := v1StringValue(ctx, req.Plan, "form", &resp.Diagnostics).ValueString()
	name := v1StringValue(ctx, req.Plan, "name", &resp.Diagnostics).ValueString()
	ref := v1StringValue(ctx, req.Plan, "client_reference", &resp.Diagnostics)
	specJSON := v1GenericSpecJSONValue(ctx, req.Plan, &resp.Diagnostics)
	selection := v1ReadBilling(ctx, req.Plan, &resp.Diagnostics)
	generatedReference := ref.IsNull() || ref.IsUnknown()
	if !req.Config.Raw.IsNull() && req.Config.Raw.IsKnown() {
		configured := v1StringValue(ctx, req.Config, "client_reference", &resp.Diagnostics)
		generatedReference = generatedReference || configured.IsNull()
	}
	if resp.Diagnostics.HasError() {
		return
	}
	if err := hostv1.ValidateExactURL(formURL, false); err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("form"), "Invalid Takoform Form URL", "form must be an exact Takoform v1 HTTPS Form URL.")
		return
	}
	if !hostv1.ValidateIdentifier(name) {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Invalid Takoform Resource name", "name must be 1..128 ASCII letters, digits, '.', '_', or '-' starting with an ASCII letter or digit.")
		return
	}
	specRaw := "{}"
	if !specJSON.IsNull() && !specJSON.IsUnknown() {
		specRaw = specJSON.ValueString()
	}
	spec, err := decodeV1SpecJSON(specRaw)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("spec_json"), "Invalid spec_json", err.Error())
		return
	}
	reference := ref.ValueString()
	if generatedReference {
		reference = uuid.NewString()
	} else if !hostv1.ValidateClientReference(reference) {
		resp.Diagnostics.AddAttributeError(path.Root("client_reference"), "Invalid client_reference", "client_reference must be valid UTF-8 of at most 128 Unicode scalar values.")
		return
	}

	support, err := r.data.getFormSupport(ctx, formURL)
	if err != nil {
		v1HostError(&resp.Diagnostics, "Host does not confirm support for "+formURL, err)
		return
	}
	settlement, err := r.data.resolveSettlement(ctx, formURL, selection, v1BillingBinding{})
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
		resp.Diagnostics.AddError("Form does not advertise private inputs", formURL)
		return
	}

	intent := hostv1.CreateResourceRequest{
		IdempotencyKey:  uuid.NewString(),
		Form:            formURL,
		Name:            name,
		ClientReference: &reference,
		Spec:            spec,
		PrivateInputs:   inputs,
		Settlement:      settlement,
	}
	planned := tfsdk.State{Schema: req.Plan.Schema, Raw: req.Plan.Raw}
	op, err := r.data.client.CreateResource(ctx, intent)
	if err != nil {
		if hostv1.IsNameConflict(err) {
			resp.Diagnostics.AddError("Takoform Resource name already exists", fmt.Sprintf("A Resource named %q already exists for %s. To manage it in this state, run terraform import with its exact Resource UID, or choose a different name.", name, formURL))
			return
		}
		if ctx.Err() == nil && hostv1.IsCreateResourceOutcomeUncertain(err) {
			if replayOp, replayErr := r.data.replayUncertainCreate(ctx, intent, err); replayErr == nil {
				r.finishCreate(ctx, planned, intent, replayOp, false, &resp.State, &resp.Diagnostics)
				return
			} else if !hostv1.IsCreateResourceOutcomeUncertain(replayErr) && !hostv1.IsNameConflict(replayErr) {
				v1HostError(&resp.Diagnostics, "Takoform create did not return an Operation", replayErr)
				return
			} else {
				err = replayErr
			}
			if generatedReference && inputs == nil && ctx.Err() == nil {
				recovered, recoveryErr := r.data.findAttemptedCreate(ctx, reference)
				if recoveryErr != nil {
					v1HostError(&resp.Diagnostics, "Cannot recover Takoform create", recoveryErr)
				} else if recovered != nil {
					r.finishCreate(ctx, planned, intent, *recovered, true, &resp.State, &resp.Diagnostics)
					return
				}
			}
		}
		if hostv1.IsNameConflict(err) {
			resp.Diagnostics.AddError("Takoform Resource name already exists", fmt.Sprintf("A Resource named %q already exists for %s. To manage it in this state, run terraform import with its exact Resource UID, or choose a different name.", name, formURL))
			return
		}
		v1HostError(&resp.Diagnostics, "Takoform create did not return an Operation", err)
		return
	}
	r.finishCreate(ctx, planned, intent, op, false, &resp.State, &resp.Diagnostics)
}

func (r *v1GenericResource) finishCreate(ctx context.Context, planned tfsdk.State, intent hostv1.CreateResourceRequest, initial hostv1.Operation, recovered bool, state *tfsdk.State, diags *diag.Diagnostics) {
	reference := *intent.ClientReference
	if initial.Generation != 1 || initial.ClientReference != nil && *initial.ClientReference != reference {
		diags.AddError("Unexpected Takoform create Operation", fmt.Sprintf("Operation %q is unrelated to the planned create identity.", initial.ID))
		return
	}
	op, waitErr := r.data.waitForOperation(ctx, initial)
	if op.ClientReference != nil && *op.ClientReference != reference {
		diags.AddError("Unexpected Takoform create Operation", fmt.Sprintf("Operation %q does not match the attempted client_reference.", op.ID))
		return
	}
	record, err := r.data.client.GetResource(ctx, op.ResourceUID, false)
	if op.Status == "failed" && hostv1.IsNotFound(err) {
		r.data.recordOperationFailure(ctx, nil, op, diags)
		return
	}
	if err == nil {
		if record.Form != intent.Form || record.Name != intent.Name || record.ClientReference == nil || *record.ClientReference != reference {
			v1HostError(diags, "Unexpected Takoform create result", fmt.Errorf("UID %q does not match the planned exact Form, name, and client_reference", record.UID))
			if op.Status == "failed" {
				r.data.recordOperationFailure(ctx, nil, op, diags)
			}
			return
		}
		if recovered {
			if err := verifyGenericRecoveredSpec(record, intent.Spec, intent.Settlement); err != nil {
				v1HostError(diags, "Cannot verify recovered Takoform Resource", err)
				return
			}
		}
	}
	if waitErr != nil {
		summary := "Cannot confirm Takoform create"
		if recovered {
			summary = "Cannot confirm recovered Takoform create"
		}
		v1HostError(diags, summary, waitErr)
	}
	if err != nil {
		v1HostError(diags, "Cannot read created Takoform Resource", err)
	} else {
		r.setAppliedNonce(ctx, &planned, intent.PrivateInputs != nil && op.Status == "succeeded", "", diags)
		if r.writeCheckedResource(ctx, &planned, intent.Form, record, diags) {
			*state = planned
		}
	}

	verified := err == nil || !recovered
	keepIdentity := state.Raw.IsNull() && verified
	if keepIdentity {
		fallback := hostv1.Resource{
			UID: op.ResourceUID, Form: intent.Form, Name: intent.Name, ClientReference: &reference,
			Generation: op.Generation, Phase: "pending", Spec: intent.Spec,
			Observed: map[string]any{}, Output: map[string]any{}, LastOperation: op.ID,
		}
		if op.Status == "failed" {
			fallback.Phase = "error"
		}
		if err == nil {
			fallback.Generation = record.Generation
			fallback.Billing = record.Billing
		}
		if err != nil && intent.Settlement != nil {
			fallback.Billing = &hostv1.ResourceBilling{Offering: intent.Settlement.Offering, AllowanceID: intent.Settlement.AllowanceID}
		}
		safe := planned
		r.setAppliedNonce(ctx, &safe, intent.PrivateInputs != nil && op.Status == "succeeded", "", diags)
		if r.writeCheckedResource(ctx, &safe, intent.Form, fallback, diags) {
			*state = safe
		}
	}
	if op.Status == "failed" {
		if state.Raw.IsNull() {
			r.data.recordOperationFailure(ctx, nil, op, diags)
		} else {
			r.data.recordOperationFailure(ctx, state, op, diags)
		}
	}
}

func verifyGenericRecoveredSpec(record hostv1.Resource, expectedSpec map[string]any, settlement *hostv1.CreateResourceSettlement) error {
	encoded, err := jsonv2.Marshal(record.Spec)
	if err != nil {
		return fmt.Errorf("UID %q has invalid spec; import the UID to reconcile it", record.UID)
	}
	actualSpec, err := decodeV1SpecJSON(string(encoded))
	if err != nil || !equalV2JSON(actualSpec, expectedSpec) {
		return fmt.Errorf("UID %q has different public desired inputs; import the UID to reconcile them", record.UID)
	}
	if v1BindingFromSettlement(settlement) != v1BindingFromResource(record) {
		return fmt.Errorf("UID %q has a different settlement binding; import the UID to reconcile it", record.UID)
	}
	return nil
}

func (r *v1GenericResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.State = req.State
	if !r.configured(&resp.Diagnostics) {
		return
	}
	uid := v1StringValue(ctx, req.State, "id", &resp.Diagnostics).ValueString()
	generation := v1ReadGeneration(ctx, req.State, &resp.Diagnostics)
	priorForm := v1StringValue(ctx, req.State, "form", &resp.Diagnostics)
	plannedForm := v1StringValue(ctx, req.Plan, "form", &resp.Diagnostics)
	priorName := v1StringValue(ctx, req.State, "name", &resp.Diagnostics)
	plannedName := v1StringValue(ctx, req.Plan, "name", &resp.Diagnostics)
	priorReference := v1StringValue(ctx, req.State, "client_reference", &resp.Diagnostics)
	plannedReference := v1StringValue(ctx, req.Plan, "client_reference", &resp.Diagnostics)
	priorSpecJSON := v1GenericSpecJSONValue(ctx, req.State, &resp.Diagnostics)
	plannedSpecJSON := v1GenericSpecJSONValue(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plannedForm.Equal(priorForm) || !plannedName.Equal(priorName) || (!plannedReference.IsNull() && !plannedReference.IsUnknown() && !plannedReference.Equal(priorReference)) {
		resp.Diagnostics.AddError("Resource identity requires replacement", "The Resource form, name, and client reference are immutable.")
		return
	}
	formURL := priorForm.ValueString()

	priorRaw := "{}"
	if !priorSpecJSON.IsNull() && !priorSpecJSON.IsUnknown() {
		priorRaw = priorSpecJSON.ValueString()
	}
	priorSpec, err := decodeV1SpecJSON(priorRaw)
	if err != nil {
		resp.Diagnostics.AddError("Invalid prior spec_json", err.Error())
		return
	}
	nextRaw := "{}"
	if !plannedSpecJSON.IsNull() && !plannedSpecJSON.IsUnknown() {
		nextRaw = plannedSpecJSON.ValueString()
	}
	nextSpec, err := decodeV1SpecJSON(nextRaw)
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("spec_json"), "Invalid spec_json", err.Error())
		return
	}

	oldBilling := v1ReadBilling(ctx, req.State, &resp.Diagnostics)
	newBilling := v1UpdateBillingSelection(ctx, req, oldBilling, &resp.Diagnostics)
	var force types.Bool
	resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root("force_update"), &force)...)
	priorNonce := v1StringValue(ctx, req.State, "private_input_nonce", &resp.Diagnostics).ValueString()
	plannedNonce := v1StringValue(ctx, req.Plan, "private_input_nonce", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	nonceChanged := !plannedNonce.IsNull() && !plannedNonce.IsUnknown() && plannedNonce.ValueString() != "" && plannedNonce.ValueString() != priorNonce
	specChanged := !equalV2JSON(priorSpec, nextSpec)
	billingChanged := newBilling != oldBilling
	applySpec := specChanged || nonceChanged || force.ValueBool() || !billingChanged

	var inputs *map[string]string
	if applySpec {
		inputs, err = r.privateInputs(ctx, req.Plan, nextSpec, priorSpec, priorNonce, false)
		if err != nil {
			resp.Diagnostics.AddError("Invalid apply-time private inputs", err.Error())
			return
		}
		if inputs != nil {
			support, supportErr := r.data.getFormSupport(ctx, formURL)
			if supportErr != nil {
				v1HostError(&resp.Diagnostics, "Host does not confirm support for "+formURL, supportErr)
				return
			}
			if !support.PrivateInputs {
				resp.Diagnostics.AddError("Form does not advertise private inputs", formURL)
				return
			}
		}
	}

	var settlement *hostv1.CreateResourceSettlement
	if billingChanged {
		settlement, err = r.data.resolveSettlement(ctx, formURL, newBilling, oldBilling)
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
				IdempotencyKey:     "tf-v1-billing-" + rand.Text(),
				ExpectedGeneration: generation,
				AllowanceID:        settlement.AllowanceID,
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
			if !r.writeCheckedResource(ctx, &candidate, formURL, record, &resp.Diagnostics) {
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

	record, op, err := r.data.updateSpec(ctx, uid, generation, nextSpec, inputs, force.ValueBool())
	failed := op != nil && op.Status == "failed"
	if err != nil || failed {
		wrote := record.UID != "" && r.writeCheckedResource(ctx, &resp.State, formURL, record, &resp.Diagnostics)
		if !wrote && failed {
			v1RecordFailedOperationMetadata(ctx, &resp.State, *op, &resp.Diagnostics)
		}
		if failed {
			r.data.recordOperationFailure(ctx, &resp.State, *op, &resp.Diagnostics)
		}
		if err != nil {
			v1HostError(&resp.Diagnostics, "Cannot update Takoform Resource", err)
		}
		return
	}
	r.setAppliedNonce(ctx, &planned, inputs != nil && op != nil && op.Status == "succeeded", priorNonce, &resp.Diagnostics)
	if r.writeCheckedResource(ctx, &planned, formURL, record, &resp.Diagnostics) {
		resp.State = planned
	}
}

func (r *v1GenericResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.State = req.State
	if !r.configured(&resp.Diagnostics) {
		return
	}
	uid := v1StringValue(ctx, req.State, "id", &resp.Diagnostics).ValueString()
	formURL := v1StringValue(ctx, req.State, "form", &resp.Diagnostics).ValueString()
	generation := v1ReadGeneration(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	op, err := r.data.client.DeleteResource(ctx, uid, hostv1.DeleteResourceRequest{
		ExpectedGeneration: generation,
		IdempotencyKey:     "tf-v1-delete-" + rand.Text(),
	})
	if hostv1.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		v1HostError(&resp.Diagnostics, "Cannot delete Takoform Resource", err)
		return
	}
	op, err = r.data.waitForOperation(ctx, op)
	if err != nil {
		record, readErr := r.data.client.GetResource(ctx, uid, false)
		if hostv1.IsNotFound(readErr) {
			resp.State.RemoveResource(ctx)
			return
		}
		if readErr == nil {
			r.writeCheckedResource(ctx, &resp.State, formURL, record, &resp.Diagnostics)
		}
		v1HostError(&resp.Diagnostics, "Cannot confirm Takoform deletion", err)
		return
	}
	if op.Status == "failed" {
		record, readErr := r.data.client.GetResource(ctx, uid, false)
		wrote := readErr == nil && r.writeCheckedResource(ctx, &resp.State, formURL, record, &resp.Diagnostics)
		if !wrote {
			v1RecordFailedOperationMetadata(ctx, &resp.State, op, &resp.Diagnostics)
		}
		r.data.recordOperationFailure(ctx, &resp.State, op, &resp.Diagnostics)
		return
	}
	resp.State.RemoveResource(ctx)
}

func v1GenericDeclaredSensitiveNames(spec map[string]any) ([]any, bool) {
	raw, exists := spec["requiredSensitiveVars"]
	if !exists {
		return nil, false
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	for _, item := range items {
		name, ok := item.(string)
		if !ok || name == "" {
			return nil, false
		}
	}
	return items, true
}

func (r *v1GenericResource) privateInputs(ctx context.Context, plan tfsdk.Plan, spec, priorSpec map[string]any, priorNonce string, create bool) (*map[string]string, error) {
	var diags diag.Diagnostics
	nonce := v1StringValue(ctx, plan, "private_input_nonce", &diags)
	if diags.HasError() {
		return nil, errors.New("cannot read private_input_nonce from the plan")
	}
	if nonce.IsNull() || nonce.IsUnknown() || nonce.ValueString() == "" {
		return nil, nil
	}
	declaredNames, hasDeclared := v1GenericDeclaredSensitiveNames(spec)
	added := hasDeclared && len(declaredNames) > 0 && !v1SensitiveNamesSubset(declaredNames, v1SensitiveNames(priorSpec))
	nonceChanged := nonce.ValueString() != priorNonce
	if !create && !added && !nonceChanged {
		return nil, nil
	}
	if r.data.runtimeInputNonce == "" || nonce.ValueString() != r.data.runtimeInputNonce {
		return nil, errors.New("supply runtime_input_nonce and matching runtime_inputs to the same provider instance and re-plan")
	}
	if !r.data.discovery.PrivateInputs {
		return nil, errors.New("the Host does not advertise private input support")
	}
	if hasDeclared {
		if len(declaredNames) == 0 {
			return nil, errors.New("private_input_nonce cannot be set when spec.requiredSensitiveVars is empty")
		}
		inputs := make(map[string]string, len(declaredNames))
		for _, raw := range declaredNames {
			key := raw.(string)
			value, ok := r.data.runtimeInputs[key]
			if !ok {
				return nil, fmt.Errorf("missing required runtime_inputs entry %q", key)
			}
			inputs[key] = value
		}
		return &inputs, nil
	}
	if len(r.data.runtimeInputs) == 0 {
		return nil, errors.New("supply runtime_inputs on the provider when setting private_input_nonce")
	}
	inputs := cloneV3RuntimeInputStrings(r.data.runtimeInputs)
	return &inputs, nil
}

func (r *v1GenericResource) setAppliedNonce(ctx context.Context, state *tfsdk.State, applied bool, prior string, diags *diag.Diagnostics) {
	nonce := types.StringNull()
	if applied {
		nonce = types.StringValue(r.data.runtimeInputNonce)
	} else if prior != "" {
		nonce = types.StringValue(prior)
	}
	diags.Append(state.SetAttribute(ctx, path.Root("private_input_nonce"), nonce)...)
}

func (r *v1GenericResource) writeCheckedResource(ctx context.Context, state *tfsdk.State, expectedForm string, record hostv1.Resource, diags *diag.Diagnostics) bool {
	if expectedForm != "" && record.Form != expectedForm {
		diags.AddError("Takoform Resource has a different Form", fmt.Sprintf("UID %q uses %q. This resource state expects %q.", record.UID, record.Form, expectedForm))
		return false
	}
	if record.LastError != nil {
		publicError := *record.LastError
		publicError.Message = r.data.redactPrivateInputValues(publicError.Message)
		record.LastError = &publicError
	}
	var projection diag.Diagnostics
	v1WriteGenericResource(ctx, state, record, &projection)
	diags.Append(projection...)
	return !projection.HasError()
}

func v1WriteGenericResource(ctx context.Context, state *tfsdk.State, record hostv1.Resource, diags *diag.Diagnostics) {
	if record.UID == "" || record.Name == "" || hostv1.ValidateExactURL(record.Form, false) != nil {
		diags.AddError("Wrong Host Resource identity", "Host returned an invalid exact Form or incomplete Resource; state was not adopted")
		return
	}
	projected := record.Spec
	if record.Confirmed != nil && (record.Confirmed.Generation < record.Generation || record.Phase == "error" || record.Phase == "pending") {
		projected = record.Confirmed.Spec
	}
	if projected == nil {
		projected = map[string]any{}
	}
	encodedSpec, err := jsonv2.Marshal(projected)
	if err != nil {
		diags.AddError("Invalid Host Resource spec", "Host spec cannot be encoded as strict JSON; state was not adopted")
		return
	}
	hostSpecVal, err := decodeV1SpecJSON(string(encodedSpec))
	if err != nil {
		diags.AddError("Invalid Host Resource spec", "Host spec is not a strict JSON object; state was not adopted")
		return
	}
	specJSON := string(encodedSpec)
	if !state.Raw.IsNull() {
		var current v1SpecJSONSemanticStringValue
		if getDiags := state.GetAttribute(ctx, path.Root("spec_json"), &current); !getDiags.HasError() && !current.IsNull() && !current.IsUnknown() {
			if currentVal, currentErr := decodeV1SpecJSON(current.ValueString()); currentErr == nil && equalV2JSON(currentVal, hostSpecVal) {
				// Preserve caller's formatting (whitespace / key order / numeric spelling)
				// when semantically equal to the Host's spec.
				specJSON = current.ValueString()
			}
		}
	}

	observed, err := jsonv2.Marshal(record.Observed)
	if err != nil {
		diags.AddError("Invalid Host observed state", "Host observed state is not strict JSON; state was not adopted")
		return
	}
	output, err := jsonv2.Marshal(record.Output)
	if err != nil {
		diags.AddError("Invalid Host Resource output", "Host output is not strict JSON; state was not adopted")
		return
	}

	var confirmed types.Int64
	if record.Confirmed == nil {
		confirmed = types.Int64Null()
	} else {
		confirmed = types.Int64Value(record.Confirmed.Generation)
	}
	clientReference := types.StringNull()
	if record.ClientReference != nil {
		clientReference = types.StringValue(*record.ClientReference)
	}
	errorCode, errorMessage := types.StringNull(), types.StringNull()
	if record.LastError != nil {
		errorCode, errorMessage = types.StringValue(record.LastError.Code), types.StringValue(record.LastError.Message)
	}
	offeringID, offeringRevision, allowanceID := types.StringNull(), types.StringNull(), types.StringNull()
	if record.Billing != nil {
		offeringID = types.StringValue(record.Billing.Offering.ID)
		offeringRevision = types.StringValue(record.Billing.Offering.Revision)
		if record.Billing.AllowanceID != nil {
			allowanceID = types.StringValue(*record.Billing.AllowanceID)
		}
	}
	if allowanceID.IsNull() && !state.Raw.IsNull() {
		var configured types.String
		if d := state.GetAttribute(ctx, path.Root("allowance_id"), &configured); !d.HasError() && configured.Equal(types.StringValue("")) {
			allowanceID = configured
		}
	}

	candidate := *state
	var writeDiags diag.Diagnostics
	setString := func(name string, value types.String) {
		writeDiags.Append(candidate.SetAttribute(ctx, path.Root(name), value)...)
	}
	setString("id", types.StringValue(record.UID))
	setString("form", types.StringValue(record.Form))
	setString("name", types.StringValue(record.Name))
	setString("client_reference", clientReference)
	setString("phase", types.StringValue(record.Phase))
	setString("observed_json", types.StringValue(string(observed)))
	setString("output_json", types.StringValue(string(output)))
	setString("last_operation", types.StringValue(record.LastOperation))
	setString("last_error_code", errorCode)
	setString("last_error_message", errorMessage)
	setString("offering_id", offeringID)
	setString("offering_revision", offeringRevision)
	setString("allowance_id", allowanceID)
	writeDiags.Append(candidate.SetAttribute(ctx, path.Root("spec_json"), v1SpecJSONSemanticStringValue{StringValue: types.StringValue(specJSON)})...)
	writeDiags.Append(candidate.SetAttribute(ctx, path.Root("generation"), types.Int64Value(record.Generation))...)
	writeDiags.Append(candidate.SetAttribute(ctx, path.Root("confirmed_generation"), confirmed)...)
	if writeDiags.HasError() {
		diags.Append(writeDiags...)
		return
	}
	*state = candidate
}
