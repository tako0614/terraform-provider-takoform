---
page_title: "takoform_durable_workflow Resource - takoform"
subcategory: "Edge Forms 1.0.0"
description: |-
  Durable Workflow definition backed by an exported Worker class on a Takoform v1 Host.
---

# takoform_durable_workflow

Manages a **DurableWorkflow** Resource
(`https://edge.forms.takoform.com/forms/DurableWorkflow/1.0.0/`) on a Takoform
v1 (`takoform.com/v1`) Host.

`takoform_durable_workflow` binds an exported class on a
[`takoform_module_worker`](module_worker.md) as a durable step-execution
workflow. Expose it to Workers via `spec.workflow_bindings` on
[`takoform_worker_version`](worker_version.md). Any change to `spec` forces
replacement.

## Example Usage

```hcl
resource "takoform_durable_workflow" "onboarding" {
  name = "user-onboarding"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.api.id
    }
    class_name = "OnboardingWorkflow"
  }
}
```

## Schema

### Required

- `name` (String) Portable Takoform Resource name (`1..128` ASCII letters,
  digits, `.`, `_`, or `-`, starting with an ASCII letter or digit). Forces
  replacement.
- `spec` (Attributes) Typed public desired input (immutable; changes force
  replacement). See [below for nested schema](#nestedatt--spec).

### Optional

- `client_reference` (String) Caller-supplied correlation identifier (UTF-8, at
  most 128 Unicode scalar values). Generated automatically when omitted.
  Changing a configured value forces replacement.
- `offering_id` (String) Settlement Offering ID (`settlement.offering.id`).
  Updated in place.
- `offering_revision` (String) Settlement Offering revision
  (`settlement.offering.revision`). Requires `offering_id`. Updated in place.
- `allowance_id` (String) Settlement Allowance ID (`settlement.allowanceId`).
  Defaults to provider `settlement_allowance_id` (`TAKOFORM_ALLOWANCE_ID`) for
  paid (`metered` or `included`) Offerings; omit for `free` Offerings (the
  provider never injects a default Allowance for `free` Offerings, and Hosts
  reject non-null `allowanceId` on `free` Offerings). Updated in place.
- `force_update` (Boolean) When `true`, sends `force: true` on update.

### Read-Only

- `id` (String) Immutable Host-issued Resource UID.
- `generation` (Number) Current desired-state generation on the Host.
- `confirmed_generation` (Number) Latest Host-confirmed generation.
- `phase` (String) Current Host lifecycle phase.
- `observed_json` (String) Strict JSON encoding of the Host's `observed` object.
- `output_json` (String) Strict JSON encoding of the Host's `output` object.
- `last_operation` (String) ID of the most recent Host Operation.
- `last_error_code` (String) Error code from `lastError`, or `null`.
- `last_error_message` (String) Redacted error message from `lastError`, or
  `null`.

<a id="nestedatt--spec"></a>
### Nested Schema for `spec`

Required:

- `worker` (Attributes) Target [`takoform_module_worker`](module_worker.md)
  reference (`{ resource_uid = string }`). Forces replacement.
- `class_name` (String) Exported ECMAScript class identifier
  (`^[A-Za-z_$][A-Za-z0-9_$]{0,63}$`, non-reserved). Forces replacement.

## Import

Import an existing `takoform_durable_workflow` using its exact Host-issued
Resource UID:

```sh
tofu import takoform_durable_workflow.onboarding <resource_uid>
```
