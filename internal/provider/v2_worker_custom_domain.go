package provider

import (
	"context"
	"errors"
	"reflect"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
)

type v2CustomDomainHostnameValidator struct{}

func (v2CustomDomainHostnameValidator) Description(context.Context) string {
	return "An ASCII dotted DNS name of at most 253 characters, with an optional final root dot."
}
func (v v2CustomDomainHostnameValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v2CustomDomainHostnameValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, ok := edgev2.CanonicalCustomDomainHostname(req.ConfigValue.ValueString()); !ok {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid WorkerCustomDomain hostname", "Use an ASCII dotted DNS name without a wildcard or an IP literal.")
	}
}

func v2CustomDomainHostname() schema.StringAttribute {
	replacement := stringplanmodifier.RequiresReplaceIf(
		func(_ context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
			planned, plannedOK := edgev2.CanonicalCustomDomainHostname(req.PlanValue.ValueString())
			prior, priorOK := edgev2.CanonicalCustomDomainHostname(req.StateValue.ValueString())
			resp.RequiresReplace = !plannedOK || !priorOK || planned != prior
		},
		"A different canonical hostname requires replacement.",
		"A different canonical hostname requires replacement.",
	)
	return schema.StringAttribute{Required: true, Validators: []validator.String{v2CustomDomainHostnameValidator{}}, PlanModifiers: []planmodifier.String{replacement}}
}

type v2WorkerAddress struct {
	hostname, url types.String
}

func (r *v2Resource) readWorkerAddress(ctx context.Context, state tfsdk.State, diags *diag.Diagnostics) v2WorkerAddress {
	address := v2WorkerAddress{hostname: types.StringNull(), url: types.StringNull()}
	if r.def.form == edgev2.WorkerEndpointURL || r.def.form == edgev2.WorkerCustomDomainURL {
		value, urlDiags := v2GetString(ctx, state, "url")
		diags.Append(urlDiags...)
		address.url = value
	}
	if r.def.form == edgev2.WorkerCustomDomainURL {
		value, hostnameDiags := v2GetString(ctx, state, "hostname")
		diags.Append(hostnameDiags...)
		address.hostname = value
	}
	return address
}

func v2CanonicalHTTPSAddress(output map[string]any) (hostname, address string, ok bool) {
	hostname, _ = output["hostname"].(string)
	address, _ = output["url"].(string)
	return hostname, address, edgev2.IsCanonicalDNSHostname(hostname) && address == "https://"+hostname+"/"
}

// Retain Terraform's authored case/root dot only after checking both
// immutables against canonical Host state. On exact-UID import no desired
// value is available, so state adopts the verified normalized Host spelling.
func (r *v2Resource) customDomainDesiredState(ctx context.Context, state tfsdk.State, record hostv2.Resource, hostname string, observed types.Object) (types.Object, error) {
	if canonical, ok := edgev2.CanonicalCustomDomainHostname(hostname); !ok || canonical != hostname || record.Spec["hostname"] != hostname {
		return types.Object{}, errors.New("the canonical output hostname must match the Host Resource hostname")
	}
	var desired types.Object
	if diags := state.GetAttribute(ctx, path.Root("spec"), &desired); diags.HasError() {
		return types.Object{}, errors.New("the retained desired spec could not be read")
	}
	if desired.IsNull() {
		return observed, nil
	}
	expected, err := v2SpecFromValue(ctx, desired, r.def)
	if err != nil || !reflect.DeepEqual(expected, record.Spec) {
		return types.Object{}, errors.New("the canonical hostname and Worker UID must match the retained desired spec")
	}
	return desired, nil
}
