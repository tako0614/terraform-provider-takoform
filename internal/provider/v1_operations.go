package provider

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev1"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv1"
)

func (r *v1Resource) findAttemptedCreate(ctx context.Context, reference string) (*hostv1.Operation, error) {
	return r.data.findAttemptedCreate(ctx, reference)
}

func (d *v1ProviderData) findAttemptedCreate(ctx context.Context, reference string) (*hostv1.Operation, error) {
	operations, err := v1CollectPages(ctx, func(page hostv1.PageOptions) (hostv1.Page[hostv1.Operation], error) {
		return d.client.ListOperations(ctx, hostv1.OperationFilters{ClientReference: &reference}, page)
	})
	if err != nil {
		return nil, err
	}
	var found *hostv1.Operation
	for _, op := range operations {
		if op.Action != "create" || op.Generation != 1 {
			continue
		}
		if op.ClientReference != nil && *op.ClientReference != reference {
			return nil, errors.New("the Host returned a create Operation with a different client_reference")
		}
		if found != nil {
			return nil, errors.New("the client_reference matches multiple create Operations; inspect those Operations or import the intended UID")
		}
		match := op
		found = &match
	}
	return found, nil
}

func (r *v1Resource) replayUncertainCreate(ctx context.Context, intent hostv1.CreateResourceRequest, cause error) (hostv1.Operation, error) {
	return r.data.replayUncertainCreate(ctx, intent, cause)
}

func (d *v1ProviderData) replayUncertainCreate(ctx context.Context, intent hostv1.CreateResourceRequest, cause error) (hostv1.Operation, error) {
	const (
		defaultReplayDelay = 25 * time.Millisecond
		maxReplayDelay     = 10 * time.Second
	)
	delay := defaultReplayDelay
	var problem *hostv1.ProblemError
	if errors.As(cause, &problem) && problem.HasRetryAfter {
		if problem.RetryAfter > maxReplayDelay {
			return hostv1.Operation{}, cause
		}
		delay = problem.RetryAfter
	}
	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return hostv1.Operation{}, ctx.Err()
		case <-timer.C:
		}
	} else if err := ctx.Err(); err != nil {
		return hostv1.Operation{}, err
	}
	return d.client.CreateResource(ctx, intent)
}

func (r *v1Resource) verifyCreateRecord(record hostv1.Resource, name, reference string) error {
	if record.Form != r.def.form || record.Name != name || record.ClientReference == nil || *record.ClientReference != reference {
		return fmt.Errorf("UID %q does not match the planned exact Form, name, and client_reference", record.UID)
	}
	return nil
}

func (r *v1Resource) verifyRecoveredSpec(record hostv1.Resource, spec map[string]any, settlement *hostv1.CreateResourceSettlement) error {
	normalized, err := edgev1.NormalizeSpec(r.def.form, record.Spec)
	if err != nil || !reflect.DeepEqual(normalized, spec) {
		return fmt.Errorf("UID %q has different public desired inputs; import the UID to reconcile them", record.UID)
	}
	if v1BindingFromSettlement(settlement) != v1BindingFromResource(record) {
		return fmt.Errorf("UID %q has a different settlement binding; import the UID to reconcile it", record.UID)
	}
	return nil
}

func isTransientOperationPollError(ctx context.Context, err error) (retryAfter time.Duration, rateOrUnavailable bool, transient bool) {
	if err == nil || ctx.Err() != nil {
		return 0, false, false
	}
	var problem *hostv1.ProblemError
	if errors.As(err, &problem) {
		if hostv1.IsTemporarilyUnavailable(err) || hostv1.IsRateLimited(err) {
			return problem.RetryAfter, true, true
		}
		if problem.StatusCode == http.StatusBadGateway || problem.StatusCode == http.StatusGatewayTimeout {
			return problem.RetryAfter, false, true
		}
		return 0, false, false
	}
	if hostv1.IsTransportError(err) {
		return 0, false, true
	}
	return 0, false, false
}

func (r *v1Resource) waitForOperation(ctx context.Context, initial hostv1.Operation) (hostv1.Operation, error) {
	return r.data.waitForOperation(ctx, initial)
}

func (d *v1ProviderData) waitForOperation(ctx context.Context, initial hostv1.Operation) (hostv1.Operation, error) {
	const (
		maxWait                = 10 * time.Minute
		maxTransientPollErrors = 5
	)
	timeout := 2 * time.Minute
	if seconds := d.discovery.Limits.OperationTimeoutSeconds; seconds > 0 {
		timeout = time.Duration(min(seconds, int64(maxWait/time.Second))) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	op := initial
	backoff := 100 * time.Millisecond
	retryAfter := initial.RetryAfter
	transientErrors := 0
	for op.Status == "pending" {
		delay := retryAfter
		if delay <= 0 {
			delay = backoff
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return op, fmt.Errorf("Operation %q is still pending: %w", op.ID, ctx.Err())
		case <-timer.C:
		}
		backoff = min(backoff*2, 3*time.Second)
		next, err := d.client.GetOperation(ctx, op.ID)
		if err != nil {
			if delayHint, rateOrUnavailable, transient := isTransientOperationPollError(ctx, err); transient {
				if rateOrUnavailable {
					retryAfter = delayHint
					continue
				}
				transientErrors++
				if transientErrors <= maxTransientPollErrors {
					retryAfter = delayHint
					continue
				}
			}
			return op, fmt.Errorf("reading Operation %q: %w", op.ID, err)
		}
		transientErrors = 0
		if next.ResourceUID != initial.ResourceUID || next.Generation != initial.Generation || next.Action != initial.Action ||
			initial.ClientReference != nil && next.ClientReference != nil && *next.ClientReference != *initial.ClientReference {
			return op, fmt.Errorf("Operation %q changed its mutation identity", op.ID)
		}
		op, retryAfter = next, next.RetryAfter
	}
	return op, nil
}

func (r *v1Resource) finishCreate(ctx context.Context, planned tfsdk.State, intent hostv1.CreateResourceRequest, initial hostv1.Operation, recovered bool, state *tfsdk.State, diags *diag.Diagnostics) {
	reference := *intent.ClientReference
	if initial.Generation != 1 || initial.ClientReference != nil && *initial.ClientReference != reference {
		diags.AddError("Unexpected Takoform create Operation", fmt.Sprintf("Operation %q is unrelated to the planned create identity.", initial.ID))
		return
	}
	op, waitErr := r.waitForOperation(ctx, initial)
	if op.ClientReference != nil && *op.ClientReference != reference {
		diags.AddError("Unexpected Takoform create Operation", fmt.Sprintf("Operation %q does not match the attempted client_reference.", op.ID))
		return
	}
	record, err := r.data.client.GetResource(ctx, op.ResourceUID, false)
	if op.Status == "failed" && hostv1.IsNotFound(err) {
		r.recordOperationFailure(ctx, nil, op, diags)
		return
	}
	if err == nil {
		if err = r.verifyCreateRecord(record, intent.Name, reference); err != nil {
			v1HostError(diags, "Unexpected Takoform create result", err)
			if op.Status == "failed" {
				r.recordOperationFailure(ctx, nil, op, diags)
			}
			return
		}
		if recovered {
			if err := r.verifyRecoveredSpec(record, intent.Spec, intent.Settlement); err != nil {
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
		if r.writeCheckedResource(ctx, &planned, record, diags) {
			*state = planned
		}
	}

	// A matching Resource or a direct create acknowledgement proves the
	// identity. A recovered Operation alone doesn't prove the Form and name.
	verified := err == nil || !recovered
	keepIdentity := state.Raw.IsNull() && verified
	if keepIdentity {
		fallback := hostv1.Resource{
			UID: op.ResourceUID, Form: r.def.form, Name: intent.Name, ClientReference: &reference,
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
		if r.writeCheckedResource(ctx, &safe, fallback, diags) {
			*state = safe
		}
	}
	if op.Status == "failed" {
		if state.Raw.IsNull() {
			r.recordOperationFailure(ctx, nil, op, diags)
		} else {
			r.recordOperationFailure(ctx, state, op, diags)
		}
	}
}

func (r *v1Resource) updateSpec(ctx context.Context, uid string, generation int64, spec map[string]any, inputs *map[string]string, force bool) (hostv1.Resource, *hostv1.Operation, error) {
	return r.data.updateSpec(ctx, uid, generation, spec, inputs, force)
}

func (d *v1ProviderData) updateSpec(ctx context.Context, uid string, generation int64, spec map[string]any, inputs *map[string]string, force bool) (hostv1.Resource, *hostv1.Operation, error) {
	request := hostv1.UpdateResourceRequest{
		ExpectedGeneration: generation, IdempotencyKey: "tf-v1-update-" + rand.Text(),
		Spec: spec, PrivateInputs: inputs,
	}
	if force {
		request.Force = &force
	}
	op, changed, err := d.client.UpdateResource(ctx, uid, request)
	if err != nil {
		return hostv1.Resource{}, nil, err
	}
	if !changed {
		record, err := d.client.GetResource(ctx, uid, false)
		if err == nil && record.Generation != generation {
			err = fmt.Errorf("Resource generation changed from %d to %d during a no-op update", generation, record.Generation)
		}
		if err == nil && inputs != nil {
			err = errors.New("the Host returned a no-op without confirming the private input update")
		}
		return record, nil, err
	}
	terminal, waitErr := d.waitForOperation(ctx, *op)
	record, err := d.client.GetResource(ctx, uid, false)
	if waitErr != nil {
		return record, &terminal, waitErr
	}
	if err == nil && terminal.Status == "succeeded" && record.Generation != terminal.Generation {
		err = fmt.Errorf("Resource generation %d differs from completed Operation generation %d", record.Generation, terminal.Generation)
	}
	return record, &terminal, err
}

func (r *v1Resource) setAppliedNonce(ctx context.Context, state *tfsdk.State, applied bool, prior string, diags *diag.Diagnostics) {
	if !edgev1.SupportsPrivateInputs(r.def.form) {
		return
	}
	nonce := types.StringNull()
	if applied {
		nonce = types.StringValue(r.data.runtimeInputNonce)
	} else if prior != "" {
		nonce = types.StringValue(prior)
	}
	diags.Append(state.SetAttribute(ctx, path.Root("private_input_nonce"), nonce)...)
}

func (r *v1Resource) recordFailedOperationMetadata(ctx context.Context, state *tfsdk.State, op hostv1.Operation, diags *diag.Diagnostics) {
	v1RecordFailedOperationMetadata(ctx, state, op, diags)
}

func v1RecordFailedOperationMetadata(ctx context.Context, state *tfsdk.State, op hostv1.Operation, diags *diag.Diagnostics) {
	diags.Append(state.SetAttribute(ctx, path.Root("generation"), types.Int64Value(op.Generation))...)
	diags.Append(state.SetAttribute(ctx, path.Root("phase"), types.StringValue("error"))...)
	diags.Append(state.SetAttribute(ctx, path.Root("last_operation"), types.StringValue(op.ID))...)
}

func (r *v1Resource) recordOperationFailure(ctx context.Context, state *tfsdk.State, op hostv1.Operation, diags *diag.Diagnostics) {
	r.data.recordOperationFailure(ctx, state, op, diags)
}

func (d *v1ProviderData) recordOperationFailure(ctx context.Context, state *tfsdk.State, op hostv1.Operation, diags *diag.Diagnostics) {
	message := d.redactPrivateInputValues(op.Error.Message)
	diags.AddError("Takoform Operation failed", fmt.Sprintf("Operation %q failed (code %s, effect %s): %s", op.ID, op.Error.Code, op.Effect, message))
	if state != nil {
		diags.Append(state.SetAttribute(ctx, path.Root("last_error_code"), types.StringValue(op.Error.Code))...)
		diags.Append(state.SetAttribute(ctx, path.Root("last_error_message"), types.StringValue(message))...)
	}
}

func (r *v1Resource) redactPrivateInputValues(message string) string {
	return r.data.redactPrivateInputValues(message)
}

func (d *v1ProviderData) redactPrivateInputValues(message string) string {
	if d == nil {
		return message
	}
	values := make([]string, 0, len(d.runtimeInputs))
	for _, value := range d.runtimeInputs {
		if value != "" {
			values = append(values, value)
		}
	}
	slices.SortFunc(values, func(a, b string) int { return len(b) - len(a) })
	for _, value := range values {
		message = strings.ReplaceAll(message, value, "[redacted]")
	}
	return message
}
