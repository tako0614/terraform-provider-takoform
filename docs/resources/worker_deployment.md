---
page_title: "takoform_worker_deployment Resource - takoform"
subcategory: "Edge Forms 1.0.0"
description: |-
  Weighted traffic rollout across one or more WorkerVersions on a Takoform v1 Host.
---

# takoform_worker_deployment

Manages a **WorkerDeployment** Resource
(`https://edge.forms.takoform.com/forms/WorkerDeployment/1.0.0/`) on a Takoform
v1 (`takoform.com/v1`) Host.

`takoform_worker_deployment` assigns traffic weights across 1 to 8
[`takoform_worker_version`](worker_version.md) revisions for a single
[`takoform_module_worker`](module_worker.md). `spec.versions` updates **in
place**; changing `spec.worker` forces replacement.

## Example Usage

```hcl
resource "takoform_worker_deployment" "api" {
  name = "api-live"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.api.id
    }
    versions = [
      {
        worker_version = { resource_uid = takoform_worker_version.api_v1.id }
        weight         = 10000
      }
    ]
  }
}
```

## Schema

### Required

- `name` (String) Portable Takoform Resource name (`1..128` ASCII letters,
  digits, `.`, `_`, or `-`, starting with an ASCII letter or digit). Forces
  replacement.
- `spec` (Attributes) Typed public desired input. See
  [below for nested schema](#nestedatt--spec).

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
  reference (`{ resource_uid = string }`). Changing this forces replacement.
- `versions` (Attributes Set) 1 to 8 unique weighted version targets (mutable
  in place). See [below for nested schema](#nestedatt--spec--versions).

<a id="nestedatt--spec--versions"></a>
### Nested Schema for `spec.versions`

Required:

- `worker_version` (Attributes) Target
  [`takoform_worker_version`](worker_version.md) reference
  (`{ resource_uid = string }`). Each `resource_uid` must be unique within
  `versions`.
- `weight` (Number) Integer traffic weight (`1..10000`). The sum of all
  `weight` values in `spec.versions` must equal exactly `10000`.

## Import

Import an existing `takoform_worker_deployment` using its exact Host-issued
Resource UID:

```sh
tofu import takoform_worker_deployment.api <resource_uid>
```
