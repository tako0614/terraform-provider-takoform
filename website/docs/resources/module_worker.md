---
page_title: "takoform_module_worker Resource - takoform"
subcategory: "Edge Forms 1.0.0"
description: |-
  Long-lived logical identity for an ES Module Worker on a Takoform v1 Host.
---

# takoform_module_worker

Manages a **ModuleWorker** Resource (`https://edge.forms.takoform.com/forms/ModuleWorker/1.0.0/`)
on a Takoform v1 (`takoform.com/v1`) Host.

`takoform_module_worker` establishes the stable logical identity of an ES
Module Worker. Code revisions and bindings are declared with
[`takoform_worker_version`](worker_version.md), traffic routing with
[`takoform_worker_deployment`](worker_deployment.md), and ingress or schedules
with [`takoform_worker_endpoint`](worker_endpoint.md),
[`takoform_worker_custom_domain`](worker_custom_domain.md), and
[`takoform_worker_cron_trigger`](worker_cron_trigger.md).

## Example Usage

```hcl
resource "takoform_module_worker" "api" {
  name = "api"

  # Optional Settlement attributes (only on Hosts advertising Discovery.settlement):
  # offering_id  = "edge-worker-standard"
  # allowance_id = "alw_01j..."
}
```

## Schema

### Required

- `name` (String) Portable Takoform Resource name (`1..128` ASCII letters,
  digits, `.`, `_`, or `-`, starting with an ASCII letter or digit). Changing
  this forces a new Resource to be created.

### Optional

- `client_reference` (String) Caller-supplied correlation identifier (UTF-8, at
  most 128 Unicode scalar values). When omitted, the provider generates a UUID
  for create crash recovery. Changing a configured value forces replacement.
- `offering_id` (String) Settlement Offering ID (mapped to the `takoform.com/v1`
  `settlement.offering.id` member). Auto-selected when the Host advertises one
  active Offering for this Form. Updated in place.
- `offering_revision` (String) Specific Settlement Offering revision
  (`settlement.offering.revision`). Requires `offering_id`. Updated in place.
- `allowance_id` (String) Settlement Allowance ID (`settlement.allowanceId`).
  Defaults to the provider's `settlement_allowance_id` (`TAKOFORM_ALLOWANCE_ID`)
  for paid (`metered` or `included`) Offerings; omit for `free` Offerings (the
  provider never injects a default Allowance for `free` Offerings, and Hosts
  reject non-null `allowanceId` on `free` Offerings). Updated in place.
- `force_update` (Boolean) When `true`, sends `force: true` on update to force
  Host reconciliation even without a spec change.

### Read-Only

- `id` (String) Immutable Host-issued Resource UID (`uid`). Pass this value to
  dependent resources as `resource_uid`.
- `generation` (Number) Current desired-state generation on the Host.
- `confirmed_generation` (Number) Latest Host-confirmed generation (`null` if
  initial creation is still unconfirmed).
- `phase` (String) Current Host lifecycle phase.
- `observed_json` (String) Strict JSON encoding of the Host's `observed` object.
- `output_json` (String) Strict JSON encoding of the Host's `output` object.
- `last_operation` (String) ID of the most recent Host Operation.
- `last_error_code` (String) Error code from the Host's `lastError`, or `null`.
- `last_error_message` (String) Redacted error message from `lastError`, or
  `null`.

## Import

Import an existing `takoform_module_worker` using its exact Host-issued
Resource UID:

```sh
tofu import takoform_module_worker.api <resource_uid>
```
