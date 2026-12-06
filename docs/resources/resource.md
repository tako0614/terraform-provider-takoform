---
page_title: "takoform_resource Resource - takoform"
subcategory: "Generic Takoform v1"
description: |-
  Manage any Takoform v1 (takoform.com/v1) Form advertised by a compatible Host using its exact Form URL and JSON spec.
---

# takoform_resource

Manages **any** Takoform v1 (`takoform.com/v1`) Resource identified by its exact
Form URL on the configured Host — including third-party Forms published outside
the 18 built-in Edge Forms `1.0.0`.

Use `takoform_resource` when:

- Your Host advertises a third-party or organization-specific Form (for example
  `https://db.forms.example/forms/PostgresDatabase/1.0.0/`).
- You want to manage a newer Form version before a dedicated typed resource is
  released.
- You are composing multiple `provider "takoform" { alias = ... }` Hosts and
  standard OpenTofu/Terraform providers (`aws`, `cloudflare`, `random`, etc.) in
  one HCL dependency graph.

`takoform_resource` obeys every Takoform v1 protocol invariant: Host Form
support verification (`GET /forms`), idempotency keys, `clientReference` create
crash recovery, generation-fenced updates and deletes (`Expected-Generation`),
HTTP `204 No Content` no-op handling, Settlement Offering/Allowance resolution
and in-place billing updates, apply-time `privateInputs`, and pure-UID import.

## Example Usage

```hcl
resource "takoform_resource" "database" {
  form = "https://db.forms.example/forms/PostgresDatabase/1.0.0/"
  name = "orders-db"

  spec_json = jsonencode({
    engine    = "postgres"
    version   = "17"
    storageGb = 20
  })
}

output "database_host" {
  value = jsondecode(takoform_resource.database.output_json).host
}
```

### Multi-Host & Apply-Time Private Inputs

```hcl
resource "takoform_resource" "cache" {
  provider            = takoform.selfhost
  form                = "https://cache.forms.example/forms/RedisCluster/1.0.0/"
  name                = "session-cache"
  private_input_nonce = var.runtime_input_nonce

  spec_json = jsonencode({
    upstreamDbHost = jsondecode(takoform_resource.database.output_json).host
    maxMemoryMb    = 1024
  })
}
```

## Semantic `spec_json` Comparison

`spec_json` must be a strict JSON object (`{...}`) with valid UTF-8, paired
Unicode surrogates, and unique object keys. It defaults to `"{}"` when omitted.

The provider compares `spec_json` semantically — ignoring object key ordering,
insignificant whitespace, and equivalent numeric spellings (such as `20` and
`20.0`) while preserving lossless exact JSON number precision. Reformatted HCL
or `jsonencode(...)` output produces zero plan drift, and `Read` preserves the
caller's formatting whenever it matches the Host's confirmed `spec`.

## Update Behavior (`FormSupport.update`)

During planning, if the configured Host advertises `update: false` for the exact
`form` URL, changing `spec_json` or `private_input_nonce` plans a replacement
(`RequiresReplace`). When the Host advertises `update: true`, `spec_json` and
`private_input_nonce` update in place via generation-fenced `PUT /resources/{uid}`.
Settlement changes (`offering_id`, `offering_revision`, `allowance_id`) always
update in place via `POST /resources/{uid}/billing`.

## Apply-Time Private Inputs (`privateInputs`)

Never place secret values in `spec_json`:

1. Configure `runtime_input_nonce` and `runtime_inputs` on the matching
   `provider "takoform"` instance.
2. Set `private_input_nonce` on the `takoform_resource` block to match
   `runtime_input_nonce`. (Omitting `private_input_nonce` never sends
   `privateInputs`, even if sibling resources on the same provider use
   `runtime_inputs`.)
3. If `spec_json` declares a `requiredSensitiveVars` array of secret names, only
   those keys are extracted from `runtime_inputs`; otherwise all entries in
   `runtime_inputs` are delivered as `privateInputs`.
4. Secret values never enter Terraform/OpenTofu state and are redacted from
   diagnostics and `last_error_message`. Rotate secrets in place by updating
   `runtime_input_nonce` and `private_input_nonce` together.

## Schema

### Required

- `form` (String) Exact Takoform v1 Form HTTPS URL supported by the configured
  Host (with a path and no query, fragment, userinfo, or dot segments). Forces
  replacement.
- `name` (String) Portable Takoform Resource name (`1..128` ASCII letters,
  digits, `.`, `_`, or `-`, starting with an ASCII letter or digit). Forces
  replacement.

### Optional

- `spec_json` (String) Strict JSON object encoding the Form's public desired
  `spec` (default `"{}"`; compared semantically). Never place secrets here.
- `private_input_nonce` (String) Local nonce matching the provider's
  `runtime_input_nonce` to trigger apply-time `privateInputs` delivery or
  rotation for Forms advertising `privateInputs: true`. Never sent in `spec`.
- `client_reference` (String) Caller-supplied correlation identifier (UTF-8, at
  most 128 Unicode scalar values). Generated automatically as a UUID when
  omitted for create crash recovery. Changing a configured value forces
  replacement.
- `offering_id` (String) Settlement Offering ID (`settlement.offering.id`).
  Auto-selected when the Host advertises exactly one active Offering for `form`.
  Updated in place.
- `offering_revision` (String) Settlement Offering revision
  (`settlement.offering.revision`). Requires `offering_id`. Updated in place.
- `allowance_id` (String) Settlement Allowance ID (`settlement.allowanceId`).
  Defaults to provider `settlement_allowance_id` (`TAKOFORM_ALLOWANCE_ID`) for
  paid (`metered` or `included`) Offerings; omit for `free` Offerings. Updated
  in place.
- `force_update` (Boolean) When `true`, sends `force: true` on update to request
  Host reconciliation even without a `spec_json` change.

### Read-Only

- `id` (String) Immutable Host-issued Resource UID.
- `generation` (Number) Current desired-state generation counter on the Host.
- `confirmed_generation` (Number) Latest Host-confirmed generation, or `null`.
- `phase` (String) Current Host lifecycle phase (`pending`, `idle`, `deleting`,
  or `error`).
- `observed_json` (String) Strict JSON encoding of the Host's `observed` object.
- `output_json` (String) Strict JSON encoding of the Host's `output` object.
  Decode with `jsondecode(...)` to wire outputs into other resources or
  providers.
- `last_operation` (String) ID of the most recent Host Operation.
- `last_error_code` (String) Error code from `lastError`, or `null`.
- `last_error_message` (String) Redacted error message from `lastError`, or
  `null`.

## Import

Import any existing Takoform v1 Resource using its pure Host-issued Resource UID:

```sh
tofu import takoform_resource.database <resource_uid>
```

Because the Host returns the Resource's exact `form` URL, `name`, `spec`, and
billing binding from `GET {root}/resources/{uid}?refresh=true`, importing by
pure UID populates all public attributes cleanly and produces zero drift with
semantically equivalent `spec_json`.
