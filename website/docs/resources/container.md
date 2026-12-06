---
page_title: "takoform_container Resource - takoform"
subcategory: "Edge Forms 1.0.0"
description: |-
  Mutable digest-pinned OCI Container workload with in-place secret rotation on a Takoform v1 Host.
---

# takoform_container

Manages a **Container** Resource
(`https://edge.forms.takoform.com/forms/Container/1.0.0/`) on a Takoform v1
(`takoform.com/v1`) Host.

`takoform_container` runs a digest-pinned OCI container image reachable from
Edge Workers via `spec.container_bindings` on
[`takoform_worker_version`](worker_version.md). All `spec` fields and
apply-time private inputs update **in place**.

## Example Usage

```hcl
resource "takoform_container" "api" {
  name                = "api-backend"
  private_input_nonce = var.runtime_input_nonce

  spec = {
    image             = "ghcr.io/example/api:1.2.0@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    http_port         = 8080
    health_path       = "/healthz"
    workload_revision = "rev-2026-01"

    environment = {
      LOG_LEVEL = "info"
    }

    required_sensitive_vars = ["DATABASE_URL"]
    outbound_internet       = false
  }
}
```

## Apply-Time Private Inputs (`privateInputs`)

Secret values are never placed in `spec` or Terraform/OpenTofu state:

1. Declare only secret **names** in `spec.required_sensitive_vars` (up to 64
   names matching `^[A-Z][A-Z0-9_]{0,63}$`, not prefixed with `CLOUDFLARE_` or
   `TAKOFORM_`, and distinct from `spec.environment` keys).
2. Supply values on the `takoform` provider via `runtime_input_nonce`
   (canonical unpadded base64url of >= 16 bytes) and `runtime_inputs`.
3. On create, adding new names to `spec.required_sensitive_vars`, or rotating
   `private_input_nonce`, the provider sends all declared values in
   `privateInputs` (`1..16384` Unicode scalar values per entry, no NUL
   characters, `<= 65536` UTF-8 bytes total) **in place**.
4. Updating public fields or removing names from `spec.required_sensitive_vars`
   without rotating `private_input_nonce` omits `privateInputs` so the Host
   preserves existing retained secrets for the remaining declared names.
5. `private_input_nonce` cannot be set when `spec.required_sensitive_vars` is
   empty.

## Schema

### Required

- `name` (String) Portable Takoform Resource name (`1..128` ASCII letters,
  digits, `.`, `_`, or `-`, starting with an ASCII letter or digit). Forces
  replacement.
- `spec` (Attributes) Typed public desired input (all fields mutable in place).
  See [below for nested schema](#nestedatt--spec).

### Optional

- `client_reference` (String) Caller-supplied correlation identifier (UTF-8, at
  most 128 Unicode scalar values). Generated automatically when omitted.
  Changing a configured value forces replacement.
- `private_input_nonce` (String) Local nonce matching the provider's
  `runtime_input_nonce` to trigger apply-time private-input delivery or
  in-place secret rotation. Not sent to the Host.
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

- `image` (String) Digest-pinned OCI image reference with an explicit registry
  (`<registry>[:port]/<repository>[:tag]@sha256:<64-lowercase-hex>`, `1..512`
  characters; registry must be a valid DNS hostname or `localhost`). Mutable in
  place.
- `http_port` (Number) Container HTTP listening port (`1..65535`). Mutable in
  place.
- `health_path` (String) Absolute HTTP health check path (`/` or `/...`,
  `1..2048` characters, no `.`/`..` path traversal or control characters).
  Mutable in place.
- `workload_revision` (String) Caller-assigned revision identifier
  (`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`). Mutable in place.

Optional:

- `environment` (Map of String) Up to 64 public environment variables (default
  `{}`). Keys must match `^[A-Za-z_][A-Za-z0-9_]{0,63}$`, cannot begin with
  `CLOUDFLARE_` or `TAKOFORM_`, and values must be `0..4096` characters without
  NUL. Mutable in place.
- `required_sensitive_vars` (Set of String) Up to 64 uppercase ASCII secret
  names (`^[A-Z][A-Z0-9_]{0,63}$`, default `[]`), not prefixed with
  `CLOUDFLARE_` or `TAKOFORM_`, and distinct from `spec.environment` keys.
  Mutable in place.
- `outbound_internet` (Boolean) Whether outbound internet access is enabled for
  the container (default `false`). Mutable in place.

## Import

Import an existing `takoform_container` using its exact Host-issued Resource
UID:

```sh
tofu import takoform_container.api <resource_uid>
```

On import, `private_input_nonce` remains `null`; existing Host-retained secrets
remain intact until you add a new name to `spec.required_sensitive_vars` or
explicitly rotate `private_input_nonce`.
