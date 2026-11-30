package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"

	"github.com/tako0614/terraform-provider-takoform/internal/edgev2"
	"github.com/tako0614/terraform-provider-takoform/internal/hostv2"
	"github.com/tako0614/terraform-provider-takoform/internal/intentv2"
	"github.com/tako0614/terraform-provider-takoform/internal/jsonv2"
)

// Only a validated Host Problem Details code identifies an authority refusal.
// Raw Host bodies and other read failures cannot establish why evidence is absent.
func v2ResourceReadDetail(err error, fallback string) string {
	var problem *hostv2.APIError
	if errors.As(err, &problem) && problem != nil &&
		(problem.Status == http.StatusUnauthorized && problem.Code == "unauthenticated" ||
			problem.Status == http.StatusForbidden && problem.Code == "forbidden") {
		return fmt.Sprintf("The Host returned HTTP %d (%s) while reading the exact Resource UID. Recheck authentication and authorization; %s", problem.Status, problem.Code, fallback)
	}
	return fallback
}

// A previous Terraform state can survive after the journal durably records an
// Update or Delete. Bind it to that exact pre-mutation fence, including the
// immediate failed predecessor when this was an explicit recovery action.
func v2StaleStateMatchesLatest(identity v2Identity, history []intentv2.Intent) bool {
	if len(history) == 0 {
		return false
	}
	latest := history[len(history)-1]
	if (latest.Action != intentv2.ActionUpdate && latest.Action != intentv2.ActionDelete) ||
		latest.Form != identity.form || latest.UID != identity.uid || latest.OperationUID != identity.uid ||
		latest.OperationID == "" || latest.Generation != strconv.FormatInt(identity.generation, 10) ||
		latest.OperationGeneration != identity.generation+1 {
		return false
	}
	if identity.intentID == "" {
		return latest.SupersedesIntentID == ""
	}
	if len(history) < 2 || latest.SupersedesIntentID != identity.intentID {
		return false
	}
	prior := history[len(history)-2]
	return prior.ID == identity.intentID && prior.OperationID == identity.operationID &&
		prior.Status == intentv2.StatusFailedReserved && prior.OperationUID == identity.uid &&
		prior.ObservedGeneration == latest.Generation && prior.Form == latest.Form && prior.Target == latest.Target
}

// Completed journal evidence survives the Host's Operation retention period.
// Re-read only the exact UID before restoring state or honoring a Delete.
func (r *v2Resource) readCompletedOperation(ctx context.Context, latest intentv2.Intent, state *tfsdk.State, diags *diag.Diagnostics) {
	record, err := r.data.client.ReadResource(ctx, latest.OperationUID)
	if latest.Status == intentv2.StatusDeleteConfirmed {
		if _, ok := v2DeletedResourceStatus(err); !ok {
			diags.AddError("v2 Delete absence unproven", v2ResourceReadDetail(err, "The exact retained UID must still return 404 or a valid 410 before state can be cleared"))
			return
		}
		state.RemoveResource(ctx)
		return
	}
	phase := "idle"
	if latest.Status == intentv2.StatusFailedReserved {
		phase = "error"
	}
	if err != nil || record.UID != latest.OperationUID || record.Form != latest.Form ||
		record.Space != latest.Target.Space || record.Name != latest.Target.Name ||
		record.Generation != latest.OperationGeneration || record.LastOperation != latest.OperationID || record.Phase != phase {
		diags.AddError("v2 completed Resource evidence mismatch", v2ResourceReadDetail(err, "The exact retained UID, Form, Space, name, generation, phase, and Operation must still match; state was not adopted"))
		return
	}
	if latest.Status == intentv2.StatusFailedReserved {
		r.writeResource(ctx, state, record, latest.ID, latest.OperationID, diags)
		diags.AddWarning("v2 Operation failed with retained UID", "The Host retains this UID/name and any known partial effects. Use an explicit update or delete on this same UID; no new Create is safe.")
		return
	}
	r.writeResource(ctx, state, record, "", "", diags)
}

func (r *v2Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	identity, err := r.identity(ctx, req.State, true)
	if err != nil {
		resp.Diagnostics.AddError("v2 state refused before Host access", err.Error())
		return
	}
	if identity.importing {
		if _, err := r.discover(ctx); err != nil {
			resp.Diagnostics.AddError("v2 discovery refused", err.Error())
			return
		}
		record, err := r.data.client.ReadResource(ctx, identity.uid)
		if err != nil || record.UID != identity.uid || record.Form != r.def.form || record.Space != identity.space || record.Generation < 1 {
			resp.Diagnostics.AddError("v2 import evidence refused", v2ResourceReadDetail(err, "An authorized exact-UID 200 Resource with this Form and Space is required; no Create or adoption-by-name occurred"))
			return
		}
		importedState := req.State
		validateBeforeBind := r.def.form == edgev2.WorkerCustomDomainURL || r.def.form == edgev2.ContainerURL
		if validateBeforeBind {
			r.writeResource(ctx, &importedState, record, "", "", &resp.Diagnostics)
			if resp.Diagnostics.HasError() {
				return
			}
		}
		target := r.target(record.Space, record.Name)
		_, err = r.data.store.BindImportedResource(ctx, intentv2.ImportRequest{Target: target, UID: identity.uid, Form: r.def.form, Evidence: intentv2.ImportEvidence{
			HostAPI: r.data.hostAPIRoot, Path: "/resources/" + identity.uid, StatusCode: http.StatusOK,
			UID: record.UID, Form: record.Form, Space: record.Space, Name: record.Name, Generation: record.Generation,
		}})
		if err != nil {
			resp.Diagnostics.AddError("v2 import custody refused", "The durable store rejected this exact UID/Form/Space/name binding; state was not adopted")
			return
		}
		resp.State = importedState
		if !validateBeforeBind {
			r.writeResource(ctx, &resp.State, record, "", "", &resp.Diagnostics)
		}
		return
	}
	target := r.target(identity.space, identity.name)
	history, err := r.data.store.Read(ctx, target)
	if err != nil {
		resp.Diagnostics.AddError("v2 intent store unavailable", "No Host request was made")
		return
	}
	imported, hasImport, err := r.data.store.ReadImportBinding(ctx, target)
	if err != nil {
		resp.Diagnostics.AddError("v2 import custody unavailable", "No Host request was made")
		return
	}
	if len(history) == 0 && (!hasImport || imported.UID != identity.uid || imported.Form != r.def.form) {
		resp.Diagnostics.AddError("v2 state lacks local custody", "This UID is not backed by an exact stored intent or explicit import; no Host request was made")
		return
	}
	if len(history) > 0 {
		latest := history[len(history)-1]
		if latest.Status == intentv2.StatusClaimed && latest.OperationID == "" {
			resp.Diagnostics.AddError("Unknown pre-ACK v2 outcome", "The durable store has an unknown original claim. Reconcile it under the original principal before any Host read or new intent; no automatic replay or adoption is safe")
			return
		}
		staleState := v2StaleStateMatchesLatest(identity, history)
		linkedCompleted := (latest.Status == intentv2.StatusApplied || latest.Status == intentv2.StatusFailedReserved || latest.Status == intentv2.StatusDeleteConfirmed) && latest.Form == identity.form &&
			latest.OperationUID == identity.uid && latest.ID == identity.intentID && latest.OperationID == identity.operationID &&
			latest.OperationGeneration == identity.generation
		if staleState || linkedCompleted {
			switch latest.Status {
			case intentv2.StatusAccepted, intentv2.StatusAcceptedFailed, intentv2.StatusApplied, intentv2.StatusFailedReserved, intentv2.StatusDeleteConfirmed:
				if _, err := r.discover(ctx); err != nil {
					resp.Diagnostics.AddError("v2 discovery refused", err.Error())
					return
				}
				resp.State = req.State
				if latest.Status == intentv2.StatusAccepted || latest.Status == intentv2.StatusAcceptedFailed {
					r.finish(ctx, latest, &resp.State, &resp.Diagnostics, 0, false)
				} else {
					r.readCompletedOperation(ctx, latest, &resp.State, &resp.Diagnostics)
				}
				return
			}
		}
		if (latest.Status == intentv2.StatusAccepted || latest.Status == intentv2.StatusAcceptedFailed) && latest.ID != identity.intentID {
			resp.Diagnostics.AddError("v2 state/journal Operation mismatch", "The retained Operation is not bound to this state or its exact pre-mutation fence; no Host request was made")
			return
		}
		if latest.Form != r.def.form || latest.Status == intentv2.StatusDeleteConfirmed ||
			(latest.OperationUID != "" && latest.OperationUID != identity.uid) {
			resp.Diagnostics.AddError("v2 state/journal identity mismatch", "The same Space/name has a different Form, UID, or confirmed deletion; no Host request was made")
			return
		}
		if latest.Status == intentv2.StatusApplied && latest.ResultGeneration != strconv.FormatInt(identity.generation, 10) ||
			latest.Status == intentv2.StatusFailedReserved && latest.ObservedGeneration != strconv.FormatInt(identity.generation, 10) {
			resp.Diagnostics.AddError("v2 state/journal generation mismatch", "The state generation differs from durable completion evidence; no Host request was made")
			return
		}
		if latest.Status == intentv2.StatusFailedReserved {
			resp.Diagnostics.AddError("v2 failed Resource linkage mismatch", "The state must retain the exact failed Operation before a same-UID recovery; no Host request was made")
			return
		}
	}
	if identity.intentID != "" {
		var pending *intentv2.Intent
		for i := range history {
			if history[i].ID == identity.intentID {
				pending = &history[i]
				break
			}
		}
		if pending == nil || pending.ID != history[len(history)-1].ID || pending.OperationID != identity.operationID ||
			pending.OperationUID != identity.uid || pending.OperationGeneration != identity.generation {
			resp.Diagnostics.AddError("v2 state Operation linkage mismatch", "The state and durable store disagree; no Host request was made")
			return
		}
		if _, err := r.discover(ctx); err != nil {
			resp.Diagnostics.AddError("v2 discovery refused", err.Error())
			return
		}
		resp.State = req.State
		r.finish(ctx, *pending, &resp.State, &resp.Diagnostics, 0, false)
		return
	}
	if _, err := r.discover(ctx); err != nil {
		resp.Diagnostics.AddError("v2 discovery refused", err.Error())
		return
	}
	record, err := r.data.client.ReadResource(ctx, identity.uid)
	if err != nil || record.UID != identity.uid || record.Form != r.def.form || record.Space != identity.space || record.Name != identity.name || record.Generation != identity.generation {
		resp.Diagnostics.AddError("v2 Resource evidence mismatch", v2ResourceReadDetail(err, "Exact UID, Form, Space, name, and generation are required. A 404/410 does not prove backend effects absent; no state was cleared"))
		return
	}
	resp.State = req.State
	r.writeResource(ctx, &resp.State, record, "", "", &resp.Diagnostics)
}

func (r *v2Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.mutateExisting(ctx, intentv2.ActionUpdate, req.State, req.Plan, &resp.State, &resp.Diagnostics)
}

func (r *v2Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	r.mutateExisting(ctx, intentv2.ActionDelete, req.State, tfsdk.Plan{}, &resp.State, &resp.Diagnostics)
}

func (r *v2Resource) mutateExisting(ctx context.Context, action intentv2.Action, old tfsdk.State, plan tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics) {
	identity, err := r.identity(ctx, old, false)
	if err != nil {
		diags.AddError("v2 state refused before Host access", err.Error())
		return
	}
	address := r.readWorkerAddress(ctx, old, diags)
	if diags.HasError() {
		return
	}
	target := r.target(identity.space, identity.name)
	history, err := r.data.store.Read(ctx, target)
	if err != nil {
		diags.AddError("v2 intent store unavailable", "No Host request was made")
		return
	}
	imported, hasImport, err := r.data.store.ReadImportBinding(ctx, target)
	if err != nil || len(history) == 0 && (!hasImport || imported.UID != identity.uid || imported.Form != r.def.form) {
		diags.AddError("v2 state lacks local custody", "The exact UID is not a locally retained intent or import; no Host request was made")
		return
	}
	if len(history) > 0 {
		latest := history[len(history)-1]
		if r.def.form == edgev2.ContainerURL && action == intentv2.ActionUpdate && v2ContainerContinuationMatches(identity, history) {
			r.resumeContainerOperation(ctx, identity, latest, plan, state, diags)
			return
		}
		if latest.Form != r.def.form || latest.Status == intentv2.StatusDeleteConfirmed ||
			(latest.OperationUID != "" && latest.OperationUID != identity.uid) {
			diags.AddError("v2 state/journal identity mismatch", "The same Space/name is bound to a different Form, UID, or confirmed deletion; no mutation was sent")
			return
		}
		if latest.Status == intentv2.StatusApplied && latest.ResultGeneration != strconv.FormatInt(identity.generation, 10) ||
			latest.Status == intentv2.StatusFailedReserved && latest.ObservedGeneration != strconv.FormatInt(identity.generation, 10) {
			diags.AddError("v2 state/journal generation mismatch", "The state generation differs from durable completion evidence; no mutation was sent")
			return
		}
		if identity.intentID != "" && (latest.ID != identity.intentID || latest.OperationID != identity.operationID) {
			diags.AddError("v2 state/journal Operation mismatch", "The retained Operation linkage differs from this state; no mutation was sent")
			return
		}
	}
	if len(history) > 0 {
		latest := history[len(history)-1]
		if latest.Status == intentv2.StatusClaimed && latest.OperationID == "" {
			diags.AddError("Unknown pre-ACK v2 outcome", "The durable store has an unknown claim. Reconcile the original principal/window/request with the operator; no automatic replay or new key is safe")
			return
		}
		if latest.Status == intentv2.StatusAccepted || latest.Status == intentv2.StatusAcceptedFailed {
			diags.AddError("Earlier v2 Operation unresolved", "Refresh and reconcile the exact accepted Operation before another explicit mutation; no new key was minted")
			return
		}
	}
	var spec map[string]any
	var private *map[string]string
	var names []string
	if action == intentv2.ActionUpdate {
		name, space, err := r.planNameSpace(ctx, plan)
		if err != nil || name != identity.name || space != identity.space {
			diags.AddError("v2 update identity changed", "Name or Space replacement requires an explicit new Resource, not an in-place update")
			return
		}
		spec, err = v2SpecFromPlan(ctx, plan, r.def)
		if err != nil {
			diags.AddError("Invalid exact Form spec", err.Error())
			return
		}
	}
	discovery, err := r.discover(ctx)
	if err != nil {
		diags.AddError("v2 discovery refused", err.Error())
		return
	}
	record, err := r.data.client.ReadResource(ctx, identity.uid)
	if err != nil || record.UID != identity.uid || record.Form != r.def.form || record.Space != identity.space || record.Name != identity.name || record.Generation != identity.generation {
		diags.AddError("v2 generation or identity fence mismatch", v2ResourceReadDetail(err, "Read and reconcile the exact UID/Form/Space/name/generation; no mutation was sent"))
		return
	}
	if r.def.form == edgev2.WorkerCustomDomainURL {
		confirmed := old
		r.writeResource(ctx, &confirmed, record, "", "", diags)
		if diags.HasError() {
			return
		}
	}
	var publicJSON []byte
	method := "DELETE"
	if action == intentv2.ActionUpdate {
		method = "PUT"
		switch r.def.form {
		case edgev2.WorkerBundleURL, edgev2.StaticAssetBundleURL, edgev2.SQLiteMigrationSetURL:
			if !reflect.DeepEqual(spec, record.Spec) {
				diags.AddError("Immutable v2 artifact changed", "Changing the artifact URL or digest requires Resource replacement; no mutation was sent")
				return
			}
		}
		if r.def.form == edgev2.WorkerCustomDomainURL && !reflect.DeepEqual(spec, record.Spec) {
			diags.AddError("Immutable WorkerCustomDomain spec changed", "Changing the canonical hostname or Worker UID requires Resource replacement; no mutation was sent")
			return
		}
		// Supplying private inputs on a new Update is explicit and must come
		// from this apply's exact process-local source. Omission preserves Host
		// values; no secret is pulled from previous state or a public spec.
		switch r.def.form {
		case edgev2.WorkerVersionURL:
			private, names, err = r.privateInputsForUpdate(identity.space, identity.name, spec)
		case edgev2.ContainerURL:
			private, names, err = r.containerPrivateInputsForUpdate(ctx, record, spec, discovery)
		}
		if err != nil {
			diags.AddError("Private inputs unavailable", err.Error())
			return
		}
		publicJSON, err = jsonv2.Marshal(hostv2.UpdateRequest{Spec: spec})
		if err != nil {
			diags.AddError("Invalid public update", "The exact request cannot be encoded")
			return
		}
	}
	supersedes := ""
	if len(history) > 0 && history[len(history)-1].Status == intentv2.StatusFailedReserved {
		supersedes = history[len(history)-1].ID
	}
	intent, err := r.data.store.Begin(ctx, intentv2.BeginRequest{
		Target: target, Action: action, Form: r.def.form, Method: method, Path: "/resources/" + identity.uid,
		UID: identity.uid, Generation: strconv.FormatInt(identity.generation, 10), SupersedesIntentID: supersedes,
		PublicJSON: publicJSON, PrivateInputNames: names, AdvertisedReplayWindowSecs: discovery.Limits.ReplayWindowSeconds,
	})
	if err != nil {
		diags.AddError("v2 intent custody refused", "The store rejected the exact UID/generation/new-intent boundary; no mutation was sent")
		return
	}
	var op hostv2.Operation
	if action == intentv2.ActionUpdate {
		op, err = r.data.client.UpdateResource(ctx, identity.uid, intent.Key, identity.generation, hostv2.UpdateRequest{Spec: spec, PrivateInputs: private})
	} else {
		op, err = r.data.client.DeleteResource(ctx, identity.uid, intent.Key, identity.generation)
	}
	if err != nil {
		diags.AddError("Unknown v2 mutation outcome", v2UnacknowledgedMutationDetail(err, "Original key/request/window remain in the durable store, but no Operation was acknowledged. Stop; no automatic replay or new key is safe."))
		return
	}
	intent, err = r.data.store.RecordAccepted(ctx, intent.ID, v2Ack(op))
	if err != nil {
		diags.AddError("Accepted v2 mutation could not be journaled", "Preserve the exact Operation and store for operator reconciliation; no new mutation is safe")
		return
	}
	*state = old
	if action == intentv2.ActionUpdate {
		*state = tfsdk.State{Schema: plan.Schema, Raw: plan.Raw}
	}
	r.writePending(ctx, state, identity.space, identity.name, op, intent.ID, address, diags)
	if diags.HasError() {
		return
	}
	r.finish(ctx, intent, state, diags, op.RetryAfterSeconds, true)
}

func (r *v2Resource) privateInputsForUpdate(space, name string, spec map[string]any) (*map[string]string, []string, error) {
	// Updates with no selected apply-time map omit privateInputs so the
	// Host retains prior values. A selected map must exactly match the
	// declaration; values are never recovered from state or journal.
	// Discovery and support were already checked for a fresh Create, but
	// their mutable advertisements are not replay authority for an Update.
	// A fresh explicit Update is checked by the Host itself.
	names, err := v2PrivateInputNames(spec)
	if err != nil {
		return nil, nil, err
	}
	values, present, err := r.selectedPrivateInputs(space, name, names)
	if err != nil {
		return nil, nil, errors.New("invalid selected apply-time private-input map")
	}
	if !present || len(names) == 0 {
		return nil, nil, nil
	}
	return &values, names, nil
}
