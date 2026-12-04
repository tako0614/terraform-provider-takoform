package hostv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"mime"
	"net/http"
	"strconv"
	"time"
)

// ProblemType identifies an RFC 9457 problem. Hosts can define additional types.
type ProblemType string

const (
	problemPrefix = "https://takoform.com/v1/problems/"

	ProblemInvalidRequest         ProblemType = problemPrefix + "invalid-request"
	ProblemUnauthenticated        ProblemType = problemPrefix + "unauthenticated"
	ProblemForbidden              ProblemType = problemPrefix + "forbidden"
	ProblemNotFound               ProblemType = problemPrefix + "not-found"
	ProblemNameConflict           ProblemType = problemPrefix + "name-conflict"
	ProblemResourceBusy           ProblemType = problemPrefix + "resource-busy"
	ProblemDependencyConflict     ProblemType = problemPrefix + "dependency-conflict"
	ProblemIdempotencyConflict    ProblemType = problemPrefix + "idempotency-conflict"
	ProblemGenerationMismatch     ProblemType = problemPrefix + "generation-mismatch"
	ProblemInvalidSpec            ProblemType = problemPrefix + "invalid-spec"
	ProblemReferenceNotFound      ProblemType = problemPrefix + "reference-not-found"
	ProblemRateLimited            ProblemType = problemPrefix + "rate-limited"
	ProblemTemporarilyUnavailable ProblemType = problemPrefix + "temporarily-unavailable"

	ProblemPaymentRequired        ProblemType = problemPrefix + "payment-required"
	ProblemPaymentFailed          ProblemType = problemPrefix + "payment-failed"
	ProblemOfferingChanged        ProblemType = problemPrefix + "offering-changed"
	ProblemAllowanceExhausted     ProblemType = problemPrefix + "allowance-exhausted"
	ProblemAllowanceStateConflict ProblemType = problemPrefix + "allowance-state-conflict"
)

var problemStatuses = map[ProblemType]int{
	ProblemInvalidRequest: 400, ProblemUnauthenticated: 401, ProblemForbidden: 403, ProblemNotFound: 404,
	ProblemNameConflict: 409, ProblemResourceBusy: 409, ProblemDependencyConflict: 409, ProblemIdempotencyConflict: 409,
	ProblemGenerationMismatch: 412, ProblemInvalidSpec: 422, ProblemReferenceNotFound: 422, ProblemRateLimited: 429,
	ProblemTemporarilyUnavailable: 503, ProblemPaymentRequired: 402, ProblemPaymentFailed: 402,
	ProblemOfferingChanged: 409, ProblemAllowanceExhausted: 409, ProblemAllowanceStateConflict: 409,
}

// ProblemError reports a refused or unexpected HTTP response. StatusCode is
// authoritative even if the upstream response has no well-formed Problem body.
type ProblemError struct {
	StatusCode    int
	Type          ProblemType
	Title         string
	Detail        string
	Instance      string
	OperationID   string
	RetryAfter    time.Duration
	HasRetryAfter bool
	Extensions    map[string]json.RawMessage
}

func (e *ProblemError) Error() string {
	// Keep untrusted diagnostics out of automatically formatted errors.
	return fmt.Sprintf("takoform v1: host returned HTTP %d", e.StatusCode)
}

func (r response) problem() *ProblemError {
	delay, hasDelay := retryAfter(r.header.Get("Retry-After"), time.Now())
	problem := &ProblemError{StatusCode: r.status, RetryAfter: delay, HasRetryAfter: hasDelay}
	media, _, _ := mime.ParseMediaType(r.header.Get("Content-Type"))
	if media != "application/problem+json" {
		return problem
	}
	var document struct {
		Type        ProblemType `json:"type"`
		Title       string      `json:"title"`
		Detail      string      `json:"detail,omitempty"`
		Status      int64       `json:"status"`
		Instance    string      `json:"instance,omitempty"`
		OperationID string      `json:"operationId,omitempty" wire:"id"`
	}
	if decodeWire(r.body, &document, false) != nil ||
		document.Status != int64(r.status) ||
		document.Type != "about:blank" && ValidateExactURL(string(document.Type), false) != nil {
		return problem
	}
	if expected := problemStatuses[document.Type]; expected != 0 && expected != r.status {
		return problem
	}
	problem.Type, problem.Title, problem.Detail = document.Type, document.Title, document.Detail
	problem.Instance, problem.OperationID = document.Instance, document.OperationID
	_ = json.Unmarshal(r.body, &problem.Extensions)
	for _, field := range []string{"type", "title", "status", "detail", "instance"} {
		delete(problem.Extensions, field)
	}
	return problem
}

// IsProblem tests the exact Problem Details type through wrapped errors.
func IsProblem(err error, kind ProblemType) bool {
	var problem *ProblemError
	return errors.As(err, &problem) && problem.Type == kind
}

func hasProblemStatus(err error, kind ProblemType) bool {
	var problem *ProblemError
	return errors.As(err, &problem) && (problem.Type == kind ||
		problemStatuses[problem.Type] == 0 && problem.StatusCode == problemStatuses[kind])
}

func IsInvalidRequest(err error) bool      { return hasProblemStatus(err, ProblemInvalidRequest) }
func IsUnauthenticated(err error) bool     { return hasProblemStatus(err, ProblemUnauthenticated) }
func IsForbidden(err error) bool           { return hasProblemStatus(err, ProblemForbidden) }
func IsNotFound(err error) bool            { return IsProblem(err, ProblemNotFound) }
func IsNameConflict(err error) bool        { return IsProblem(err, ProblemNameConflict) }
func IsResourceBusy(err error) bool        { return IsProblem(err, ProblemResourceBusy) }
func IsDependencyConflict(err error) bool  { return IsProblem(err, ProblemDependencyConflict) }
func IsIdempotencyConflict(err error) bool { return IsProblem(err, ProblemIdempotencyConflict) }
func IsGenerationMismatch(err error) bool  { return hasProblemStatus(err, ProblemGenerationMismatch) }
func IsInvalidSpec(err error) bool         { return IsProblem(err, ProblemInvalidSpec) }
func IsReferenceNotFound(err error) bool   { return IsProblem(err, ProblemReferenceNotFound) }
func IsRateLimited(err error) bool         { return hasProblemStatus(err, ProblemRateLimited) }
func IsTemporarilyUnavailable(err error) bool {
	return hasProblemStatus(err, ProblemTemporarilyUnavailable)
}
func IsPaymentRequired(err error) bool        { return IsProblem(err, ProblemPaymentRequired) }
func IsPaymentFailed(err error) bool          { return IsProblem(err, ProblemPaymentFailed) }
func IsOfferingChanged(err error) bool        { return IsProblem(err, ProblemOfferingChanged) }
func IsAllowanceExhausted(err error) bool     { return IsProblem(err, ProblemAllowanceExhausted) }
func IsAllowanceStateConflict(err error) bool { return IsProblem(err, ProblemAllowanceStateConflict) }

func retryAfter(value string, now time.Time) (time.Duration, bool) {
	if delay, err := strconv.ParseUint(value, 10, 64); err == nil {
		if delay > uint64(math.MaxInt64/int64(time.Second)) {
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(delay) * time.Second, true
	}
	if date, err := http.ParseTime(value); err == nil {
		return max(0, date.Sub(now)), true
	}
	return 0, false
}
