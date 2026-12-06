---
page_title: "takoform_queue_consumer Resource - takoform"
subcategory: "Edge Forms 1.0.0"
description: |-
  Attach a ModuleWorker queue handler as a consumer of an AtLeastOnceQueue on a Takoform v1 Host.
---

# takoform_queue_consumer

Manages a **QueueConsumer** Resource
(`https://edge.forms.takoform.com/forms/QueueConsumer/1.0.0/`) on a Takoform v1
(`takoform.com/v1`) Host.

`takoform_queue_consumer` delivers batches from an
[`takoform_at_least_once_queue`](at_least_once_queue.md) to a
[`takoform_module_worker`](module_worker.md) exporting the `queue` handler.
Batching, concurrency, retry tuning, and `dead_letter_queue` update **in
place**; changing `spec.queue` or `spec.worker` forces replacement.

## Example Usage

```hcl
resource "takoform_at_least_once_queue" "jobs_dlq" {
  name = "background-jobs-dlq"

  spec = {
    message_retention_seconds = 604800
  }
}

resource "takoform_queue_consumer" "jobs" {
  name = "background-jobs-consumer"

  spec = {
    queue                     = { resource_uid = takoform_at_least_once_queue.jobs.id }
    worker                    = { resource_uid = takoform_module_worker.api.id }
    max_batch_size            = 10
    max_batch_timeout_seconds = 5
    max_concurrency           = 4
    max_retries               = 3
    retry_delay_seconds       = 30
    dead_letter_queue         = { resource_uid = takoform_at_least_once_queue.jobs_dlq.id }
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

- `queue` (Attributes) Source
  [`takoform_at_least_once_queue`](at_least_once_queue.md) reference
  (`{ resource_uid = string }`). Changing this forces replacement.
- `worker` (Attributes) Consumer [`takoform_module_worker`](module_worker.md)
  reference (`{ resource_uid = string }`). Changing this forces replacement.
- `max_batch_size` (Number) Maximum messages per batch (`1..100`). Mutable in
  place.
- `max_batch_timeout_seconds` (Number) Maximum seconds to wait before flushing
  a partial batch (`0..60`). Mutable in place.
- `max_concurrency` (Number) Maximum concurrent consumer invocations
  (`1..250`). Mutable in place.
- `max_retries` (Number) Maximum delivery retries (`0..100`). Mutable in place.
- `retry_delay_seconds` (Number) Delay in seconds before retrying a failed
  message (`0..43200`). Mutable in place.

Optional:

- `dead_letter_queue` (Attributes) Optional dead-letter
  [`takoform_at_least_once_queue`](at_least_once_queue.md) reference
  (`{ resource_uid = string }`). Must not reference the same queue as
  `spec.queue`. Mutable in place.

## Import

Import an existing `takoform_queue_consumer` using its exact Host-issued
Resource UID:

```sh
tofu import takoform_queue_consumer.jobs <resource_uid>
```
