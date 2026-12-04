package provider

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

type v1BillingBinding struct {
	id        string
	revision  string
	allowance string
}

func (r *v1Resource) modifyAllowancePlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data == nil || r.data.discovery.Settlement == nil || req.Config.Raw.IsNull() || !req.Config.Raw.IsKnown() ||
		req.State.Raw.IsNull() || !resp.Plan.Raw.Equal(req.State.Raw) {
		return
	}
	// A null Optional+Computed value may inherit the prior allowance in
	// Terraform's proposed state. A free Offering still needs a detach plan.
	configured := v1StringValue(ctx, req.Config, "allowance_id", &resp.Diagnostics)
	prior := v1ReadBilling(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() || !configured.IsNull() || prior.id == "" || prior.revision == "" || prior.allowance == "" {
		return
	}
	offering, err := r.selectOffering(ctx, prior)
	if err != nil {
		v1HostError(&resp.Diagnostics, "Cannot check the current Takoform Offering for allowance removal", err)
		return
	}
	if offering.Pricing == "free" {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("allowance_id"), types.StringNull())...)
		v1MarkMutationOutputsUnknown(ctx, resp)
	}
}

func v1ReadBilling(ctx context.Context, values v1AttributeReader, diags *diag.Diagnostics) v1BillingBinding {
	return v1BillingBinding{
		id:        v1StringValue(ctx, values, "offering_id", diags).ValueString(),
		revision:  v1StringValue(ctx, values, "offering_revision", diags).ValueString(),
		allowance: v1StringValue(ctx, values, "allowance_id", diags).ValueString(),
	}
}

func v1UpdateBillingSelection(ctx context.Context, req resource.UpdateRequest, prior v1BillingBinding, diags *diag.Diagnostics) v1BillingBinding {
	next := v1ReadBilling(ctx, req.Plan, diags)
	if next.id == "" {
		next.id = prior.id
	}
	sameOffering := next.id == prior.id
	if !req.Config.Raw.IsNull() && req.Config.Raw.IsKnown() {
		configuredRevision := v1StringValue(ctx, req.Config, "offering_revision", diags)
		if !sameOffering && !configuredRevision.IsUnknown() && configuredRevision.ValueString() == "" {
			next.revision = ""
		}
		configuredAllowance := v1StringValue(ctx, req.Config, "allowance_id", diags)
		if !configuredAllowance.IsUnknown() {
			next.allowance = configuredAllowance.ValueString()
		}
	}
	if sameOffering && next.revision == "" {
		next.revision = prior.revision
	}
	return next
}

func v1BindingFromSettlement(s *hostv1.CreateResourceSettlement) v1BillingBinding {
	if s == nil {
		return v1BillingBinding{}
	}
	result := v1BillingBinding{id: s.Offering.ID, revision: s.Offering.Revision}
	if s.AllowanceID != nil {
		result.allowance = *s.AllowanceID
	}
	return result
}

func v1BindingFromResource(record hostv1.Resource) v1BillingBinding {
	if record.Billing == nil {
		return v1BillingBinding{}
	}
	return v1BindingFromSettlement(&hostv1.CreateResourceSettlement{
		Offering: record.Billing.Offering, AllowanceID: record.Billing.AllowanceID,
	})
}

func (r *v1Resource) resolveSettlement(ctx context.Context, selection, prior v1BillingBinding) (*hostv1.CreateResourceSettlement, error) {
	if r.data.discovery.Settlement == nil {
		if selection != (v1BillingBinding{}) {
			return nil, errors.New("the Host does not advertise settlement; remove the resource's billing selection")
		}
		return nil, nil
	}
	if selection.id == "" && selection.revision != "" {
		return nil, errors.New("offering_revision requires offering_id")
	}
	offering, err := r.selectOffering(ctx, selection)
	if err != nil {
		return nil, err
	}

	settlement := &hostv1.CreateResourceSettlement{
		Offering: hostv1.OfferingRef{ID: offering.ID, Revision: offering.Revision},
	}
	switch offering.Pricing {
	case "free":
		if selection.allowance != "" {
			settlement.AllowanceID = &selection.allowance
		}
	case "metered", "included":
		allowance := selection.allowance
		if allowance == "" && offering.ID == prior.id && offering.Revision == prior.revision {
			allowance = prior.allowance
		}
		if allowance == "" {
			allowance = r.data.settlementAllowanceID
		}
		if allowance == "" {
			return nil, fmt.Errorf("Offering %q requires an Allowance; set allowance_id or settlement_allowance_id", offering.ID)
		}
		settlement.AllowanceID = &allowance
	default:
		return nil, fmt.Errorf("Offering %q uses unrecognized pricing %q", offering.ID, offering.Pricing)
	}
	return settlement, nil
}

func (r *v1Resource) selectOffering(ctx context.Context, selection v1BillingBinding) (hostv1.Offering, error) {
	if selection.revision != "" {
		offering, err := r.data.client.GetOfferingRevision(ctx, selection.id, selection.revision)
		if err != nil {
			return hostv1.Offering{}, err
		}
		if offering.Form != r.def.form {
			return hostv1.Offering{}, fmt.Errorf("Offering %q revision %q belongs to %s, expected %s", selection.id, selection.revision, offering.Form, r.def.form)
		}
		return offering, nil
	}
	offerings, err := v1CollectPages(ctx, func(page hostv1.PageOptions) (hostv1.Page[hostv1.Offering], error) {
		return r.data.client.ListOfferings(ctx, r.def.form, page)
	})
	if err != nil {
		return hostv1.Offering{}, err
	}
	var matches []hostv1.Offering
	var available []string
	for _, offering := range offerings {
		if offering.Form != r.def.form {
			continue
		}
		available = append(available, offering.ID+" ("+offering.Revision+")")
		if selection.id == "" || selection.id == offering.ID {
			matches = append(matches, offering)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	slices.Sort(available)
	choices := strings.Join(slices.Compact(available), ", ")
	if choices == "" {
		return hostv1.Offering{}, fmt.Errorf("the Host advertises no active Offering for %s", r.def.form)
	}
	if len(matches) == 0 {
		return hostv1.Offering{}, fmt.Errorf("Offering %q is unavailable for %s. Available offerings: %s", selection.id, r.def.form, choices)
	}
	return hostv1.Offering{}, fmt.Errorf("set offering_id and, if needed, offering_revision to select one Offering for %s. Available offerings: %s", r.def.form, choices)
}

func v1CollectPages[T any](ctx context.Context, fetch func(hostv1.PageOptions) (hostv1.Page[T], error)) ([]T, error) {
	var results []T
	var page hostv1.PageOptions
	cursors := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		result, err := fetch(page)
		if err != nil {
			return nil, err
		}
		results = append(results, result.Items...)
		if result.NextCursor == nil {
			return results, nil
		}
		if cursors[*result.NextCursor] {
			return nil, errors.New("the Host repeated a pagination cursor")
		}
		cursors[*result.NextCursor] = true
		page.Cursor = result.NextCursor
	}
}
