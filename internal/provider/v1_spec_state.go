package provider

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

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
			values[name] = v2Null(attribute.GetType())
			continue
		}
		if name == "vars_json" {
			encoded, err := jsonv2.Marshal(item)
			if err != nil {
				return types.Object{}, err
			}
			values[name] = types.StringValue(string(encoded))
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
	var endpointURL, hostname types.String
	addressForm := def.form == edgev1.WorkerEndpointURL || def.form == edgev1.WorkerCustomDomainURL
	if rawValue, present := record.Output["url"]; addressForm && present {
		raw, ok := rawValue.(string)
		parsed, parseErr := url.Parse(raw)
		if !ok || parseErr != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			diags.AddError("Invalid Host address output", "Expected a canonical HTTPS URL; state was not adopted")
			return
		}
		endpointURL = types.StringValue(raw)
	}
	if raw, present := record.Output["hostname"]; def.form == edgev1.WorkerCustomDomainURL && present {
		name, _ := raw.(string)
		canonical, ok := edgev1.CanonicalCustomDomainHostname(name)
		if !ok || name != canonical {
			diags.AddError("Invalid Host custom domain output", "Expected a canonical hostname; state was not adopted")
			return
		}
		hostname = types.StringValue(name)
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
