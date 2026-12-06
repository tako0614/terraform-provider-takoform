---
page_title: "takoform_worker_custom_domain Resource - takoform"
subcategory: "Edge Forms 1.0.0"
description: |-
  Custom HTTPS domain routing for a ModuleWorker on a Takoform v1 Host.
---

# takoform_worker_custom_domain

Manages a **WorkerCustomDomain** Resource
(`https://edge.forms.takoform.com/forms/WorkerCustomDomain/1.0.0/`) on a
Takoform v1 (`takoform.com/v1`) Host.

`takoform_worker_custom_domain` binds an ASCII DNS hostname to a
[`takoform_module_worker`](module_worker.md) and exports the Host-confirmed
canonical `hostname` and `url`. Any change to `spec` forces replacement.

## Example Usage

```hcl
resource "takoform_worker_custom_domain" "api" {
  name = "api-custom-domain"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.api.id
    }
    hostname = "api.example.com"
  }
}

output "custom_domain_url" {
  value = takoform_worker_custom_domain.api.url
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
- `hostname` (String) Canonical lowercase hostname reported by the Host for
  this custom domain (from `output.hostname`).
- `url` (String) Canonical HTTPS address (`https://<hostname>/`) reported by
  the Host for this custom domain (from `output.url`).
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
- `hostname` (String) Multi-label ASCII DNS name (at most 253 characters, no
  IPv4 spellings). Compared semantically after lowercasing and stripping an
  optional trailing root dot (`.`) so equivalent spellings (for example
  `Api.Example.com.` vs `api.example.com`) produce no plan diff, including
  after import. Changing to a different DNS name forces replacement.

## Import

Import an existing `takoform_worker_custom_domain` using its exact Host-issued
Resource UID:

```sh
tofu import takoform_worker_custom_domain.api <resource_uid>
```
