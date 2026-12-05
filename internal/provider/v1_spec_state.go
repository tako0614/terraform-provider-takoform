package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

var (
	_ basetypes.StringTypable                    = v1HostnameSemanticStringType{}
	_ basetypes.StringValuableWithSemanticEquals = v1HostnameSemanticStringValue{}
)

// v1HostnameSemanticStringType preserves the user's authored hostname spelling
// (case and optional root dot) while comparing via CanonicalCustomDomainHostname.
type v1HostnameSemanticStringType struct{ basetypes.StringType }

func (t v1HostnameSemanticStringType) Equal(other attr.Type) bool {
	otherType, ok := other.(v1HostnameSemanticStringType)
	return ok && t.StringType.Equal(otherType.StringType)
}

func (v1HostnameSemanticStringType) String() string { return "v1HostnameSemanticStringType" }

func (t v1HostnameSemanticStringType) ValueFromString(_ context.Context, value basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return v1HostnameSemanticStringValue{StringValue: value}, nil
}

func (t v1HostnameSemanticStringType) ValueFromTerraform(ctx context.Context, value tftypes.Value) (attr.Value, error) {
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
		return nil, fmt.Errorf("unexpected error converting StringValue to semantic hostname string: %v", diags)
	}
	return converted, nil
}

func (v1HostnameSemanticStringType) ValueType(context.Context) attr.Value {
	return v1HostnameSemanticStringValue{}
}

type v1HostnameSemanticStringValue struct{ basetypes.StringValue }

func (v v1HostnameSemanticStringValue) Equal(other attr.Value) bool {
	otherValue, ok := other.(v1HostnameSemanticStringValue)
	return ok && v.StringValue.Equal(otherValue.StringValue)
}

func (v v1HostnameSemanticStringValue) Type(context.Context) attr.Type {
	return v1HostnameSemanticStringType{}
}

func (v v1HostnameSemanticStringValue) StringSemanticEquals(_ context.Context, other basetypes.StringValuable) (bool, diag.Diagnostics) {
	otherValue, ok := other.(v1HostnameSemanticStringValue)
	if !ok {
		var diags diag.Diagnostics
		diags.AddError("Invalid hostname comparison", "Terraform supplied an unexpected value type for custom domain hostname comparison.")
		return false, diags
	}
	if v.IsNull() || v.IsUnknown() || otherValue.IsNull() || otherValue.IsUnknown() {
		return v.IsNull() && otherValue.IsNull() || v.IsUnknown() && otherValue.IsUnknown(), nil
	}
	left, leftOK := edgev1.CanonicalCustomDomainHostname(v.ValueString())
	right, rightOK := edgev1.CanonicalCustomDomainHostname(otherValue.ValueString())
	if !leftOK || !rightOK {
		return false, nil
	}
	return left == right, nil
}

func v1Null(t attr.Type) attr.Value {
	if _, ok := t.(v1HostnameSemanticStringType); ok {
		return v1HostnameSemanticStringValue{StringValue: types.StringNull()}
	}
	return v2Null(t)
}

func v1SpecFromPlan(ctx context.Context, plan tfsdk.Plan, def v1FormDef) (map[string]any, error) {
	if def.spec == nil {
		return map[string]any{}, nil
	}
	var value types.Object
	if diags := plan.GetAttribute(ctx, path.Root("spec"), &value); diags.HasError() {
		return nil, errors.New("typed spec could not be decoded")
	}
	if value.IsNull() || value.IsUnknown() {
		return nil, errors.New("typed spec must be known")
	}
	return v1SpecFromValue(ctx, value, def)
}

func v1SpecFromValue(ctx context.Context, value types.Object, def v1FormDef) (map[string]any, error) {
	// The typed object codec projects HCL names to their JSON names. Validation,
	// defaults and ordering of the resulting spec come from the exact Edge Form.
	wire, err := v2ObjectToWire(ctx, value, def.spec)
	if err != nil {
		return nil, err
	}
	normalized, err := edgev1.NormalizeSpec(def.form, wire)
	if err != nil {
		return nil, fmt.Errorf("typed spec does not match the exact Form: %w", err)
	}
	if _, err := jsonv2.Marshal(normalized); err != nil {
		return nil, errors.New("typed spec cannot be encoded as strict JSON")
	}
	return normalized, nil
}

func v1ValidatePartialSpecFromPlan(ctx context.Context, plan tfsdk.Plan, def v1FormDef) error {
	if def.spec == nil {
		return nil
	}
	var value types.Object
	if diags := plan.GetAttribute(ctx, path.Root("spec"), &value); diags.HasError() {
		return errors.New("typed spec could not be decoded")
	}
	if value.IsNull() || value.IsUnknown() {
		return nil
	}
	wire, err := v1PartialObjectToWire(ctx, value, def.spec)
	if err != nil {
		return err
	}
	if err := edgev1.ValidatePartialSpec(def.form, wire); err != nil {
		return fmt.Errorf("typed spec does not match the exact Form: %w", err)
	}
	return nil
}

func v1PartialObjectToWire(ctx context.Context, value types.Object, attrs map[string]schema.Attribute) (map[string]any, error) {
	out := make(map[string]any, len(attrs))
	for key, attribute := range attrs {
		item := value.Attributes()[key]
		if item == nil || item.IsNull() {
			continue
		}
		if item.IsUnknown() {
			out[v2WireName(key)] = edgev1.Unknown
			continue
		}
		if key == "vars_json" {
			str, ok := item.(basetypes.StringValuable)
			if !ok {
				return nil, errors.New("vars_json must be a string")
			}
			stringValue, diags := str.ToStringValue(ctx)
			if diags.HasError() {
				return nil, errors.New("vars_json must be a string")
			}
			parsed, err := jsonv2.Decode([]byte(stringValue.ValueString()))
			if err != nil {
				return nil, errors.New("vars_json must be strict JSON")
			}
			obj, ok := parsed.(map[string]any)
			if !ok {
				return nil, errors.New("vars_json must be a JSON object")
			}
			out["vars"] = obj
			continue
		}
		wire, err := v1PartialValueToWire(ctx, item, attribute)
		if err != nil {
			return nil, fmt.Errorf("spec.%s: %w", key, err)
		}
		out[v2WireName(key)] = wire
	}
	return out, nil
}

func v1PartialValueToWire(ctx context.Context, value attr.Value, attribute schema.Attribute) (any, error) {
	if value.IsUnknown() {
		return edgev1.Unknown, nil
	}
	if value.IsNull() {
		return nil, errors.New("required value is null")
	}
	switch v := value.(type) {
	case basetypes.StringValuable:
		stringValue, diags := v.ToStringValue(ctx)
		if diags.HasError() {
			return nil, errors.New("invalid string value")
		}
		return stringValue.ValueString(), nil
	case types.Int64:
		return json.Number(fmt.Sprintf("%d", v.ValueInt64())), nil
	case types.Bool:
		return v.ValueBool(), nil
	case types.Object:
		nested, ok := attribute.(schema.SingleNestedAttribute)
		if !ok {
			return nil, errors.New("unexpected nested object")
		}
		return v1PartialObjectToWire(ctx, v, nested.Attributes)
	case types.List:
		return v1PartialCollectionToWire(ctx, v.Elements(), attribute)
	case types.Set:
		return v1PartialCollectionToWire(ctx, v.Elements(), attribute)
	case types.Map:
		out := make(map[string]any, len(v.Elements()))
		for name, elem := range v.Elements() {
			if elem.IsUnknown() {
				out[name] = edgev1.Unknown
				continue
			}
			str, ok := elem.(types.String)
			if !ok || str.IsNull() {
				return nil, errors.New("string map values must be non-null strings")
			}
			out[name] = str.ValueString()
		}
		return out, nil
	default:
		return nil, errors.New("unsupported typed spec attribute")
	}
}

func v1PartialCollectionToWire(ctx context.Context, elements []attr.Value, attribute schema.Attribute) ([]any, error) {
	var itemAttribute schema.Attribute
	switch nested := attribute.(type) {
	case schema.ListNestedAttribute:
		itemAttribute = schema.SingleNestedAttribute{Attributes: nested.NestedObject.Attributes}
	case schema.SetNestedAttribute:
		itemAttribute = schema.SingleNestedAttribute{Attributes: nested.NestedObject.Attributes}
	default:
		itemAttribute = schema.StringAttribute{}
	}
	out := make([]any, 0, len(elements))
	for _, item := range elements {
		converted, err := v1PartialValueToWire(ctx, item, itemAttribute)
		if err != nil {
			return nil, err
		}
		out = append(out, converted)
	}
	return out, nil
}

func v1StateSpec(ctx context.Context, def v1FormDef, spec map[string]any) (attr.Value, error) {
	normalized, err := edgev1.NormalizeSpec(def.form, spec)
	if err != nil {
		return nil, fmt.Errorf("Host spec does not match the exact Form: %w", err)
	}
	if def.spec == nil {
		return nil, nil
	}
	// Round-trip the normalized representation so the generic field codec
	// sees the same lossless JSON numbers as it sees on the wire.
	encoded, err := jsonv2.Marshal(normalized)
	if err != nil {
		return nil, errors.New("Host spec cannot be encoded as strict JSON")
	}
	decoded, err := jsonv2.Decode(encoded)
	if err != nil {
		return nil, errors.New("Host spec is not strict JSON")
	}
	return v1ObjectFromWire(ctx, def.spec, decoded.(map[string]any))
}

func v1ObjectFromWire(ctx context.Context, attrs map[string]schema.Attribute, wire map[string]any) (types.Object, error) {
	attrTypes := make(map[string]attr.Type, len(attrs))
	values := make(map[string]attr.Value, len(attrs))
	for name, attribute := range attrs {
		attrTypes[name] = attribute.GetType()
		item, exists := wire[v2WireName(name)]
		if !exists {
			values[name] = v1Null(attribute.GetType())
			continue
		}
		if name == "vars_json" {
			encoded, err := jsonv2.Marshal(item)
			if err != nil {
				return types.Object{}, err
			}
			customValue, diags := (v2JSONSemanticStringType{}).ValueFromString(ctx, types.StringValue(string(encoded)))
			if diags.HasError() {
				return types.Object{}, errors.New("Host vars_json cannot enter typed state")
			}
			values[name] = customValue
			continue
		}
		value, err := v2ValueFromWire(ctx, attribute, item)
		if err != nil {
			return types.Object{}, fmt.Errorf("Host spec field %s is invalid: %w", name, err)
		}
		values[name] = value
	}
	object, diags := types.ObjectValue(attrTypes, values)
	if diags.HasError() {
		return types.Object{}, errors.New("Host spec cannot enter typed state")
	}
	return object, nil
}

// v1WriteResource only mutates the response state after the exact Resource and
// all public projections have passed validation. Secret values are never read
// from Host responses or written into Terraform state.
func v1WriteResource(ctx context.Context, state *tfsdk.State, def v1FormDef, record hostv1.Resource, diags *diag.Diagnostics) {
	if record.UID == "" || record.Form != def.form || record.Name == "" {
		diags.AddError("Wrong Host Resource identity", "Host returned a different exact Form or incomplete Resource; state was not adopted")
		return
	}
	projected := record.Spec
	if record.Confirmed != nil && (record.Confirmed.Generation < record.Generation || record.Phase == "error" || record.Phase == "pending") {
		projected = record.Confirmed.Spec
	}
	spec, err := v1StateSpec(ctx, def, projected)
	if err != nil {
		diags.AddError("Invalid Host Resource spec", err.Error()+"; state was not adopted")
		return
	}
	if def.spec != nil && !state.Raw.IsNull() {
		var current types.Object
		if getDiags := state.GetAttribute(ctx, path.Root("spec"), &current); !getDiags.HasError() && !current.IsNull() && !current.IsUnknown() {
			currentWire, wireErr := v1SpecFromValue(ctx, current, def)
			hostWire, hostErr := edgev1.NormalizeSpec(def.form, projected)
			if wireErr == nil && hostErr == nil && reflect.DeepEqual(currentWire, hostWire) {
				// Keep the user's accepted representation (for example hostname
				// case or JSON whitespace) when it normalizes to the Host value.
				spec = current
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
	endpointURL, hostname := types.StringNull(), types.StringNull()
	addressForm := def.form == edgev1.WorkerEndpointURL || def.form == edgev1.WorkerCustomDomainURL
	if addressForm {
		rawURL, hasURL := record.Output["url"]
		rawHost, hasHost := record.Output["hostname"]
		if hasURL || hasHost {
			name, hostOK := rawHost.(string)
			canonical, canonicalOK := edgev1.CanonicalCustomDomainHostname(name)
			urlStr, urlOK := rawURL.(string)
			if !hasHost || !hasURL || !hostOK || !canonicalOK || name != canonical || !urlOK || urlStr != "https://"+name+"/" {
				diags.AddError("Invalid Host address output", "Expected a canonical hostname and matching HTTPS URL https://<hostname>/; state was not adopted")
				return
			}
			hostname = types.StringValue(name)
			endpointURL = types.StringValue(urlStr)
		}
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

	// Write to a private copy so a projection failure leaves the caller's
	// operation fallback state untouched.
	candidate := *state
	var writeDiags diag.Diagnostics
	setString := func(name string, value types.String) {
		writeDiags.Append(candidate.SetAttribute(ctx, path.Root(name), value)...)
	}
	setString("id", types.StringValue(record.UID))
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
	writeDiags.Append(candidate.SetAttribute(ctx, path.Root("generation"), types.Int64Value(record.Generation))...)
	writeDiags.Append(candidate.SetAttribute(ctx, path.Root("confirmed_generation"), confirmed)...)
	if spec != nil {
		writeDiags.Append(candidate.SetAttribute(ctx, path.Root("spec"), spec)...)
	}
	if def.form == edgev1.WorkerEndpointURL {
		setString("hostname", hostname)
		setString("endpoint_url", endpointURL)
	}
	if def.form == edgev1.WorkerCustomDomainURL {
		setString("url", endpointURL)
		setString("hostname", hostname)
	}
	if writeDiags.HasError() {
		diags.Append(writeDiags...)
		return
	}
	*state = candidate
}
