package hostv1

import (
	"context"
	"errors"
	"net/http"
	"time"
)

func (c *Client) ListOfferings(ctx context.Context, form string, page PageOptions) (Page[Offering], error) {
	return listPage[Offering](ctx, c, "/offerings", offeringsCatalog, page, nil, queryFilter{"form", form, "exact"})
}

func (c *Client) GetOfferingRevision(ctx context.Context, id, revision string) (Offering, error) {
	if !identifierPattern.MatchString(id) || !identifierPattern.MatchString(revision) {
		return Offering{}, errors.New("takoform v1: invalid offering ID or revision")
	}
	var result Offering
	_, err := c.api(ctx, request{method: http.MethodGet, path: "/offerings/" + id + "/revisions/" + revision,
		access: offeringsCatalog}, &result, http.StatusOK)
	if err != nil {
		return Offering{}, err
	}
	if result.ID != id || result.Revision != revision {
		return Offering{}, errors.New("takoform v1: unexpected offering ID or revision")
	}
	return result, nil
}

// GetBillingSummary reads the Host's current billing period.
func (c *Client) GetBillingSummary(ctx context.Context) (BillingSummary, error) {
	var result BillingSummary
	_, err := c.api(ctx, request{method: http.MethodGet, path: "/billing/summary"}, &result, http.StatusOK)
	return result, err
}

func (c *Client) CreateAllowance(ctx context.Context, req CreateAllowanceRequest) (Allowance, error) {
	if !validString("exact", req.Method, false) || !validString("asset", req.Asset, false) ||
		!capPattern.MatchString(string(req.MaxAmount)) ||
		req.WindowSeconds != nil && !validPositiveInteger(*req.WindowSeconds) ||
		req.ClientReference != nil && !validString("reference", *req.ClientReference, false) {
		return Allowance{}, errors.New("takoform v1: invalid create allowance request")
	}
	if err := validateExtensions(req.Extensions); err != nil {
		return Allowance{}, err
	}
	result, err := c.allowanceMutation(ctx, request{
		method: http.MethodPost, path: "/allowances", key: req.IdempotencyKey,
		input: req, paymentCredential: req.PaymentCredential,
	}, "")
	if err == nil && (result.HTTPStatus == http.StatusAccepted) != (result.Status == "pending") {
		return Allowance{}, errors.New("takoform v1: unexpected create allowance status")
	}
	return result, err
}

func (c *Client) ListAllowances(ctx context.Context, filters AllowanceFilters, page PageOptions) (Page[Allowance], error) {
	return listPage[Allowance](ctx, c, "/allowances", protected, page, filters.ClientReference,
		queryFilter{"status", filters.Status, "allowanceStatus"})
}

func (c *Client) GetAllowance(ctx context.Context, id string) (Allowance, error) {
	if !identifierPattern.MatchString(id) {
		return Allowance{}, errors.New("takoform v1: invalid allowance ID")
	}
	var result Allowance
	r, err := c.api(ctx, request{method: http.MethodGet, path: "/allowances/" + id}, &result, http.StatusOK)
	if err != nil {
		return Allowance{}, err
	}
	if result.ID != id {
		return Allowance{}, errors.New("takoform v1: unexpected allowance ID")
	}
	result.HTTPStatus = r.status
	result.RetryAfter, _ = retryAfter(r.header.Get("Retry-After"), time.Now())
	return result, nil
}

func (c *Client) FundAllowance(ctx context.Context, id string, req FundAllowanceRequest) (Allowance, error) {
	if !identifierPattern.MatchString(id) || req.AddAmount != "" && !capPattern.MatchString(string(req.AddAmount)) ||
		req.ExtendSeconds != 0 && !validPositiveInteger(req.ExtendSeconds) ||
		!positiveAmount(req.AddAmount) && req.ExtendSeconds == 0 {
		return Allowance{}, errors.New("takoform v1: invalid fund allowance request")
	}
	if err := validateExtensions(req.Extensions); err != nil {
		return Allowance{}, err
	}
	return c.allowanceMutation(ctx, request{
		method: http.MethodPost, path: "/allowances/" + id + "/fund", key: req.IdempotencyKey,
		input: req, paymentCredential: req.PaymentCredential,
	}, id)
}

func (c *Client) CloseAllowance(ctx context.Context, id, idempotencyKey string) (Allowance, error) {
	if !identifierPattern.MatchString(id) {
		return Allowance{}, errors.New("takoform v1: invalid allowance ID")
	}
	result, err := c.allowanceMutation(ctx, request{
		method: http.MethodPost, path: "/allowances/" + id + "/close", key: idempotencyKey,
	}, id)
	if err == nil && (result.HTTPStatus == http.StatusAccepted && result.Status != "closing" ||
		result.HTTPStatus == http.StatusOK && result.Status != "closed") {
		return Allowance{}, errors.New("takoform v1: unexpected close allowance status")
	}
	return result, err
}

func (c *Client) allowanceMutation(ctx context.Context, req request, id string) (Allowance, error) {
	var result Allowance
	r, err := c.api(ctx, req, &result, http.StatusOK, http.StatusAccepted)
	if err != nil {
		return Allowance{}, err
	}
	if id != "" && result.ID != id {
		return Allowance{}, errors.New("takoform v1: unexpected allowance ID")
	}
	result.HTTPStatus = r.status
	result.RetryAfter, _ = retryAfter(r.header.Get("Retry-After"), time.Now())
	return result, nil
}

func (c *Client) ListAllowanceUsage(ctx context.Context, id string, filters AllowanceUsageFilters, page PageOptions) (Page[UsageRecord], error) {
	if !identifierPattern.MatchString(id) {
		return Page[UsageRecord]{}, errors.New("takoform v1: invalid allowance ID")
	}
	if filters.From != "" && filters.To != "" {
		start, _ := parseTimestamp(filters.From)
		end, _ := parseTimestamp(filters.To)
		if start.After(end) {
			return Page[UsageRecord]{}, errors.New("takoform v1: invalid usage date range")
		}
	}
	result, err := listPage[UsageRecord](ctx, c, "/allowances/"+id+"/usage", protected, page, nil,
		queryFilter{"resourceUid", filters.ResourceUID, "id"},
		queryFilter{"from", filters.From, "timestamp"},
		queryFilter{"to", filters.To, "timestamp"},
	)
	if err != nil {
		return Page[UsageRecord]{}, err
	}
	for _, item := range result.Items {
		if item.AllowanceID != id {
			return Page[UsageRecord]{}, errors.New("takoform v1: unexpected usage allowance ID")
		}
	}
	return result, nil
}

func (c *Client) UpdateResourceBilling(ctx context.Context, uid string, req UpdateResourceBillingRequest) (Resource, error) {
	if !identifierPattern.MatchString(uid) || !validBinding(req.Offering, req.AllowanceID) {
		return Resource{}, errors.New("takoform v1: invalid resource billing binding")
	}
	if err := validateExtensions(req.Extensions); err != nil {
		return Resource{}, err
	}
	var result Resource
	_, err := c.api(ctx, request{method: http.MethodPost, path: "/resources/" + uid + "/billing",
		input: req, key: req.IdempotencyKey, generation: &req.ExpectedGeneration}, &result, http.StatusOK)
	if err != nil {
		return Resource{}, err
	}
	if result.UID != uid || result.Generation <= req.ExpectedGeneration {
		return Resource{}, errors.New("takoform v1: unexpected resource billing response")
	}
	return result, nil
}
