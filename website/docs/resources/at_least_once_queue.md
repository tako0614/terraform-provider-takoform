---
page_title: "takoform_at_least_once_queue Resource - takoform"
subcategory: "Edge Forms 1.0.0"
description: |-
  At-least-once durable message queue on a Takoform v1 Host.
---

# takoform_at_least_once_queue

Manages an **AtLeastOnceQueue** Resource
(`https://edge.forms.takoform.com/forms/AtLeastOnceQueue/1.0.0/`) on a Takoform
v1 (`takoform.com/v1`) Host.

Bind the queue to producers via `spec.queue_producer_bindings` on
[`takoform_worker_version`](worker_version.md) and attach consumers via
[`takoform_queue_consumer`](queue_consumer.md). All `spec` fields update **in
place**.

## Example Usage

```hcl
resource "takoform_at_least_once_queue" "jobs" {
  name = "background-jobs"

  spec = {
    message_retention_seconds = 345600
    delivery_delay_seconds    = 0
  }
}
```

## Schema

### Required

- `name` (String) Portable Takoform Resource name (`1..128` ASCII letters,
  digits, `.`, `_`, or `-`, starting with an ASCII letter or digit). Forces
  replacement.
- `spec` (Attributes) Typed public desired input (mutable in place). See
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

- `message_retention_seconds` (Number) Integer message retention duration in
  seconds (`60..1209600`, from 1 minute to 14 days). Mutable in place.

Optional:

- `delivery_delay_seconds` (Number) Integer default delivery delay in seconds
  (`0..43200`, up to 12 hours). Defaults to `0`. Mutable in place.

## Import

Import an existing `takoform_at_least_once_queue` using its exact Host-issued
Resource UID:

```sh
tofu import takoform_at_least_once_queue.jobs <resource_uid>
```
