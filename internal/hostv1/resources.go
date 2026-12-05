package hostv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"
)

func (c *Client) CreateResource(ctx context.Context, req CreateResourceRequest) (Operation, error) {
	if !identifierPattern.MatchString(req.Name) || !validString("exact", req.Form, false) ||
		req.ClientReference != nil && !validString("reference", *req.ClientReference, false) {
		return Operation{}, errors.New("takoform v1: invalid create resource identity")
	}
	if req.Settlement != nil && !validBinding(&req.Settlement.Offering, req.Settlement.AllowanceID) {
		return Operation{}, errors.New("takoform v1: invalid create resource settlement")
	}
	if err := validateResourceInput(req.Spec, req.PrivateInputs, req.Extensions); err != nil {
		return Operation{}, err
	}
	op, _, err := c.resourceMutation(ctx, request{
		method: http.MethodPost, path: "/resources", key: req.IdempotencyKey, input: req,
		trackAmbiguousTransport: true,
	}, "create", "", 1)
	if errors.Is(err, errAmbiguousCreateTransport) || isServerProblem(err) {
		return Operation{}, &createResourceOutcomeUncertainError{cause: err}
	}
	return op, err
}

// IsCreateResourceOutcomeUncertain reports failures where a resource create
// may have reached the Host but no reliable result was received.
func IsCreateResourceOutcomeUncertain(err error) bool {
	var uncertain *createResourceOutcomeUncertainError
	return errors.As(err, &uncertain)
}

type createResourceOutcomeUncertainError struct{ cause error }

func (e *createResourceOutcomeUncertainError) Error() string { return e.cause.Error() }
func (e *createResourceOutcomeUncertainError) Unwrap() error { return e.cause }

type transportError struct{ cause error }

func (e *transportError) Error() string { return e.cause.Error() }
func (e *transportError) Unwrap() error { return e.cause }

// IsTransportError reports network or HTTP transport failures (as opposed to
// protocol responses, size limits, or malformed payloads).
func IsTransportError(err error) bool {
	var te *transportError
	return errors.As(err, &te)
}

var errAmbiguousCreateTransport = errors.New("takoform v1: ambiguous create transport failure")

type ambiguousCreateTransportError struct{ cause error }

func (e *ambiguousCreateTransportError) Error() string { return e.cause.Error() }
func (e *ambiguousCreateTransportError) Unwrap() []error {
	return []error{e.cause, errAmbiguousCreateTransport}
}

func wrapTransportError(req request, err error, network bool) error {
	if network {
		err = &transportError{cause: err}
	}
	if req.trackAmbiguousTransport {
		return &ambiguousCreateTransportError{cause: err}
	}
	return err
}

func isServerProblem(err error) bool {
	var p *ProblemError
	return errors.As(err, &p) && p.StatusCode >= 500 && p.StatusCode <= 599
}

func (c *Client) ListResources(ctx context.Context, filters ResourceFilters, page PageOptions) (Page[Resource], error) {
	return listPage[Resource](ctx, c, "/resources", protected, page, filters.ClientReference,
		queryFilter{"name", filters.Name, "id"},
		queryFilter{"form", filters.Form, "exact"},
		queryFilter{"interface", filters.Interface, "exact"},
		queryFilter{"phase", filters.Phase, "phase"},
		queryFilter{"references", filters.References, "id"},
		queryFilter{"allowanceId", filters.AllowanceID, "id"},
	)
}

func (c *Client) GetResource(ctx context.Context, uid string, refresh bool) (Resource, error) {
	if !identifierPattern.MatchString(uid) {
		return Resource{}, errors.New("takoform v1: invalid resource UID")
	}
	var query url.Values
	if refresh {
		query = url.Values{"refresh": {"true"}}
	}
	var result Resource
	_, err := c.api(ctx, request{method: http.MethodGet, path: "/resources/" + uid, query: query}, &result, http.StatusOK)
	if err != nil {
		return Resource{}, err
	}
	if result.UID != uid {
		return Resource{}, errors.New("takoform v1: unexpected resource UID")
	}
	return result, nil
}

// UpdateResource returns (nil, false, nil) for the Host's 204 no-op. A
// non-nil Operation represents a change accepted by the Host.
func (c *Client) UpdateResource(ctx context.Context, uid string, req UpdateResourceRequest) (*Operation, bool, error) {
	if !identifierPattern.MatchString(uid) {
		return nil, false, errors.New("takoform v1: invalid resource UID")
	}
	if err := validateResourceInput(req.Spec, req.PrivateInputs, req.Extensions); err != nil {
		return nil, false, err
	}
	op, changed, err := c.resourceMutation(ctx, request{
		method: http.MethodPut, path: "/resources/" + uid, key: req.IdempotencyKey,
		generation: &req.ExpectedGeneration, input: req,
	}, "update", uid, req.ExpectedGeneration+1)
	if err != nil || !changed {
		return nil, false, err
	}
	return &op, true, nil
}

func (c *Client) DeleteResource(ctx context.Context, uid string, req DeleteResourceRequest) (Operation, error) {
	if !identifierPattern.MatchString(uid) {
		return Operation{}, errors.New("takoform v1: invalid resource UID")
	}
	op, _, err := c.resourceMutation(ctx, request{
		method: http.MethodDelete, path: "/resources/" + uid, key: req.IdempotencyKey,
		generation: &req.ExpectedGeneration,
	}, "delete", uid, req.ExpectedGeneration+1)
	return op, err
}

func (c *Client) resourceMutation(ctx context.Context, req request, action, uid string, generation int64) (Operation, bool, error) {
	statuses := []int{http.StatusOK, http.StatusAccepted}
	if req.method == http.MethodPut {
		statuses = append(statuses, http.StatusNoContent)
	}
	var op Operation
	r, err := c.api(ctx, req, &op, statuses...)
	if err != nil {
		return Operation{}, false, err
	}
	if r.status == http.StatusNoContent {
		return Operation{}, false, nil
	}
	if op.Action != action || uid != "" && op.ResourceUID != uid || op.Generation != generation ||
		(r.status == http.StatusAccepted) != (op.Status == "pending") {
		return Operation{}, false, errors.New("takoform v1: unexpected mutation operation")
	}
	op.RetryAfter, _ = retryAfter(r.header.Get("Retry-After"), time.Now())
	return op, true, nil
}

func (c *Client) ListOperations(ctx context.Context, filters OperationFilters, page PageOptions) (Page[Operation], error) {
	return listPage[Operation](ctx, c, "/operations", protected, page, filters.ClientReference,
		queryFilter{"resourceUid", filters.ResourceUID, "id"},
		queryFilter{"status", filters.Status, "operationStatus"},
	)
}

func (c *Client) GetOperation(ctx context.Context, id string) (Operation, error) {
	if !identifierPattern.MatchString(id) {
		return Operation{}, errors.New("takoform v1: invalid operation ID")
	}
	var result Operation
	r, err := c.api(ctx, request{method: http.MethodGet, path: "/operations/" + id}, &result, http.StatusOK)
	if err != nil {
		return Operation{}, err
	}
	if result.ID != id {
		return Operation{}, errors.New("takoform v1: unexpected operation ID")
	}
	result.RetryAfter, _ = retryAfter(r.header.Get("Retry-After"), time.Now())
	return result, nil
}

func validateResourceInput(spec map[string]any, inputs *map[string]string, extensions Extensions) error {
	if spec == nil || inputs != nil && *inputs == nil {
		return errors.New("takoform v1: spec and supplied privateInputs must be JSON objects")
	}
	return validateExtensions(extensions)
}

func validateExtensions(extensions Extensions) error {
	for key := range extensions {
		if ValidateExactURL(key, false) != nil {
			return errors.New("takoform v1: invalid extension identity")
		}
	}
	return nil
}

func validateDiscoveryExtensions(extensions map[string]json.RawMessage) error {
	for key, value := range extensions {
		if ValidateExactURL(key, false) != nil || len(bytes.TrimSpace(value)) == 0 || bytes.TrimSpace(value)[0] != '{' {
			return errors.New("takoform v1: invalid discovery extension")
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(value, &object); err != nil || object == nil {
			return errors.New("takoform v1: invalid discovery extension")
		}
	}
	return nil
}

func validBinding(offering *OfferingRef, allowanceID *string) bool {
	return (offering == nil || identifierPattern.MatchString(offering.ID) && identifierPattern.MatchString(offering.Revision)) &&
		(allowanceID == nil || identifierPattern.MatchString(*allowanceID))
}
