---
page_title: "Takoform Provider"
description: |-
  Manage all 18 Takoform Edge Forms 1.0.0 and any arbitrary Takoform v1 Form via takoform_resource on any compatible Takoform v1 (takoform.com/v1) Host with Terraform or OpenTofu.
---

# Takoform Provider

The Takoform provider (`registry.terraform.io/tako0614/takoform`) maps typed
OpenTofu and Terraform resources — plus the generic
[`takoform_resource`](resources/resource.md) — to exact Form contracts served by
any compatible Host. The Host runs the service, owns runtime placement,
credentials, and billing execution; the provider manages schemas, validation,
generation-fenced updates, import by exact Resource UID, and state.

| Use | Provider | Protocol | Reference |
| --- | --- | --- | --- |
| Current Takoform v1 target | **5.0.0** | `takoform.com/v1` | [Getting started](getting-started.md) · [日本語](ja/getting-started.md) |
| Legacy Registry release | **4.1.0** published | `forms.takoform.com/v1` | [Versions and compatibility](../website/docs/versions.md) |

## Provider 5.0.0 (Takoform v1)

Provider 5.0.0 targets **Takoform v1** (`takoform.com/v1`) over HTTP/JSON using
Terraform Plugin Protocol v6, maps all **18 exact Edge Forms `1.0.0`** — for
example
[ModuleWorker 1.0.0](https://edge.forms.takoform.com/forms/ModuleWorker/1.0.0/)
— from `github.com/tako0614/takoform-forms`, and includes generic
[`takoform_resource`](resources/resource.md) so you can manage **any** Takoform
v1 Form advertised by a Host (including third-party Forms). Provider SemVer,
Form definitions, and Host support are independent.

Registry availability is determined by the live listing and exact-version
readback, not this reference. Availability is verified, not declared by this
immutable documentation. Check both before changing a consumer pin.
**Provider 4 state is not automatically translated to Provider 5.** Keep
existing Provider 4 workspaces on Provider 4 unless an operator plans and
verifies a separate migration.

Always use the fully-qualified source address
`registry.terraform.io/tako0614/takoform` so both OpenTofu and Terraform
resolve the exact Registry namespace:

```hcl
terraform {
  required_providers {
    takoform = {
      source  = "registry.terraform.io/tako0614/takoform"
      version = "~> 5.0"
    }
  }
}

provider "takoform" {
  endpoint = "https://host.example"
  # Supply credentials via TAKOFORM_TOKEN or TAKOFORM_TOKEN_FILE rather than hard-coding tokens in HCL.
  # Optional default Allowance for Hosts with Settlement enabled (or set TAKOFORM_ALLOWANCE_ID):
  # settlement_allowance_id = "alw_01j..."
}

resource "takoform_module_worker" "api" {
  name = "api"
}

resource "takoform_edge_kv_namespace" "cache" {
  name = "api-cache"
}
```

Initialize, plan, and apply with OpenTofu or Terraform:

```sh
export TAKOFORM_ENDPOINT="https://host.example"
export TAKOFORM_TOKEN="<bearer-token>"

tofu init
tofu plan
tofu apply
```

Source-tag verification is separate from Registry installation; when the
`v5.0.0` tag resolves to the intended reviewed source, the exact checkout is:

```sh
git clone https://github.com/tako0614/terraform-provider-takoform.git
cd terraform-provider-takoform
git checkout --detach v5.0.0
```

## Authentication & Direct Login

On configure, the provider reads `GET /.well-known/takoform` from `endpoint`,
verifies `api == "takoform.com/v1"`, and routes API calls to the discovered
`baseUrl` (which must share the exact origin of `endpoint`).

Supply your Bearer credential through one of two mutually exclusive paths:

1. **Static Bearer token (`TAKOFORM_TOKEN` or `token`)**: Best for CI, local
   shells, and Windows. Prefer `TAKOFORM_TOKEN` so secrets stay out of HCL and
   `.tfvars` files.
2. **Rotated token file (`TAKOFORM_TOKEN_FILE` or `token_file`)**: Best for
   runners that rotate credentials via atomic file replacement. The provider
   reopens the file on every authenticated Host request.
   - Must be a regular file (1 to 8,192 bytes) owned by the provider process
     user with permissions `0600` (no group or other access bits).
   - No symlinks anywhere in the path, no `..` traversal segments, and no
     whitespace or trailing newline (RFC 6750 `b64token` characters only).
   - Supported on Linux, macOS, FreeBSD, OpenBSD, and NetBSD. On Windows, use
     `TAKOFORM_TOKEN` / `token`.

### Obtaining a token (Direct Login & `/account`)

Takoform v1 Hosts that advertise `login: true` in `/.well-known/takoform`
support OAuth-free **Direct Login**:

1. Initiate login with `POST {root}/login` (`{"clientName": "tofu"}`).
2. Open the returned `verificationUrl` in a browser, confirm the `userCode`,
   and sign in to your Host account (or manage active sessions and tokens from
   your Host's `/account` portal if provided).
3. Poll `POST {root}/login/{id}/poll` with `pollSecret` until `status` is
   `"approved"` to receive a revocable Bearer token.
4. Verify the active principal at any time with `GET {root}/me`, and list or
   revoke sessions via `GET {root}/login/sessions` and
   `DELETE {root}/login/sessions/{id}`.

### Local loopback development

Non-loopback endpoints strictly require HTTPS. For local development against a
loopback Host (for example `http://127.0.0.1:8787` or `http://[::1]:8787`),
explicitly opt in with `allow_insecure_loopback = true`:

```hcl
provider "takoform" {
  endpoint                = "http://127.0.0.1:8787"
  allow_insecure_loopback = true
}
```

## Provider Configuration Reference

| Attribute | Type | Env Variable | Description |
| --- | --- | --- | --- |
| `endpoint` | String | `TAKOFORM_ENDPOINT` | **Required** (attribute or env). Exact Host origin (e.g. `https://host.example`), with no path, query, fragment, or userinfo. |
| `host_api_root` | String | — | Optional exact Host API base URL without a trailing slash (same origin as `endpoint`). When set, must match `Discovery.baseUrl`. |
| `token` | String (Sensitive) | `TAKOFORM_TOKEN` | Optional Bearer token. Mutually exclusive with `token_file` / `TAKOFORM_TOKEN_FILE`. |
| `token_file` | String | `TAKOFORM_TOKEN_FILE` | Optional path to a private `0600` Bearer token file re-read per request (POSIX only). Mutually exclusive with `token` / `TAKOFORM_TOKEN`. |
| `settlement_allowance_id` | String | `TAKOFORM_ALLOWANCE_ID` | Optional default Settlement Allowance ID used only for paid (`metered` or `included`) Offerings when a resource omits `allowance_id`. Never injected for `free` Offerings. |
| `runtime_input_nonce` | String | — | Optional execution-owner nonce for apply-time private inputs. Must be canonical unpadded base64url of at least 16 bytes (22–128 characters, zero trailing unused bits). Required whenever `runtime_inputs` is set. |
| `runtime_inputs` | Map of String (Sensitive) | — | Optional ephemeral secret values delivered as `privateInputs` during apply for `takoform_worker_version`, `takoform_container`, and `takoform_resource` blocks setting `private_input_nonce`. Never written to state. |
| `allow_insecure_loopback` | Bool | — | Optional (default `false`). Permits plain `http://` only for explicit IPv4 or IPv6 loopback origins. |

## Settlement (`offering_id`, `offering_revision`, `allowance_id`)

Hosts that enable the Takoform v1 **Settlement Profile** advertise a
`settlement` object in `/.well-known/takoform` and publish priced Offerings
(`GET {root}/offerings`). Every resource exposes three optional, computed
top-level attributes that populate the `takoform.com/v1` `settlement` request
object:

- `offering_id` — Offering identifier to bind the resource to. If omitted and
  the Host advertises exactly one active Offering for the resource's Form, the
  provider selects it automatically. If multiple Offerings exist, set
  `offering_id` explicitly.
- `offering_revision` — Specific Offering revision. Requires `offering_id`.
- `allowance_id` — Allowance ID authorizing spend for this resource.
  - For `metered` or `included` Offerings, the provider resolves `allowance_id`
    from the resource attribute, then the prior binding on an unchanged
    Offering, then the provider's `settlement_allowance_id` /
    `TAKOFORM_ALLOWANCE_ID`.
  - For `free` Offerings, **omit `allowance_id`**. The provider never injects
    `settlement_allowance_id` / `TAKOFORM_ALLOWANCE_ID` for `free` Offerings,
    and Hosts reject a non-null `allowanceId` on `free` Offerings. (If prior or
    imported state carries an `allowance_id` on a `free` Offering, removing
    `allowance_id` from HCL detaches it in place during update.)
- Changing `offering_id`, `offering_revision`, or `allowance_id` updates the
  resource's billing binding in place via
  `POST {root}/resources/{uid}/billing` without replacing the resource.
- On Hosts that do **not** advertise `Discovery.settlement`, omit
  `offering_id`, `offering_revision`, and `allowance_id`.

```hcl
provider "takoform" {
  endpoint                = "https://host.example"
  settlement_allowance_id = var.allowance_id
}

# Paid Offering: inherits provider settlement_allowance_id unless overridden.
resource "takoform_edge_kv_namespace" "sessions" {
  name        = "sessions"
  offering_id = "edge-kv-standard"
  # allowance_id = "alw_override"
}

# Free Offering: omit allowance_id; the provider never injects settlement_allowance_id.
resource "takoform_module_worker" "api" {
  name = "api"
}

resource "takoform_worker_endpoint" "api" {
  name = "api-endpoint"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.api.id
    }
  }
}
```

## Apply-Time Private Inputs (`privateInputs`)

[`takoform_worker_version`](resources/worker_version.md),
[`takoform_container`](resources/container.md), and arbitrary Forms managed via
[`takoform_resource`](resources/resource.md) separate public configuration from
secret runtime values:

1. Declare only secret **names** in `spec.required_sensitive_vars` (uppercase
   ASCII identifiers matching `^[A-Z][A-Z0-9_]{0,63}$`, up to 64 names).
2. Supply the secret **values** on the provider via `runtime_inputs` alongside
   a `runtime_input_nonce` (for example generated with
   `openssl rand -base64 16 | tr '+/' '-_' | tr -d '='`).
3. Values are sent directly in the `takoform.com/v1` `privateInputs` request
   field (1–16,384 Unicode scalar values per entry, no NUL characters, at most
   65,536 UTF-8 bytes total), are **never written to Terraform/OpenTofu state**,
   and are redacted from diagnostics.
4. To rotate secret values later, update `runtime_input_nonce` (or set
   `private_input_nonce` on the resource to match the provider's
   `runtime_input_nonce`):
   - On `takoform_worker_version`, rotating `private_input_nonce` forces
     replacement (WorkerVersions are immutable).
   - On `takoform_container`, rotating `private_input_nonce` updates private
     inputs in place.

```hcl
variable "runtime_input_nonce" {
  type = string
}

variable "app_secret" {
  type      = string
  sensitive = true
  ephemeral = true
}

provider "takoform" {
  endpoint            = "https://host.example"
  runtime_input_nonce = var.runtime_input_nonce
  runtime_inputs = {
    APP_SECRET = var.app_secret
  }
}

resource "takoform_container" "api" {
  name                = "api-container"
  private_input_nonce = var.runtime_input_nonce

  spec = {
    image                   = "ghcr.io/example/api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    http_port               = 8080
    health_path             = "/healthz"
    workload_revision       = "rev-1"
    required_sensitive_vars = ["APP_SECRET"]
  }
}
```

## Resource reference

All 19 Takoform v1 resources — generic
[`takoform_resource`](resources/resource.md) plus the 18 typed Edge Forms
`1.0.0` — share common lifecycle attributes (`name`, `client_reference`,
`offering_id`, `offering_revision`, `allowance_id`, `force_update`) and
read-only Host status attributes (`id`, `generation`, `confirmed_generation`,
`phase`, `observed_json`, `output_json`, `last_operation`, `last_error_code`,
`last_error_message`).

### Generic Resource (Any Takoform v1 Form)

| Resource | Exact Form URL | Update Behavior |
| --- | --- | --- |
| [`takoform_resource`](resources/resource.md) | Any exact HTTPS Form URL supported by the Host (`form`) | In-place `spec_json` & `private_input_nonce` when Host advertises `update: true`; forces replace when `update: false`; Settlement updates in place |

### Typed Edge Forms 1.0.0

| Resource | Exact Form URL | Update Behavior |
| --- | --- | --- |
| [`takoform_module_worker`](resources/module_worker.md) | `https://edge.forms.takoform.com/forms/ModuleWorker/1.0.0/` | Identity only (empty spec) |
| [`takoform_worker_bundle`](resources/worker_bundle.md) | `https://edge.forms.takoform.com/forms/WorkerBundle/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_static_asset_bundle`](resources/static_asset_bundle.md) | `https://edge.forms.takoform.com/forms/StaticAssetBundle/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_worker_version`](resources/worker_version.md) | `https://edge.forms.takoform.com/forms/WorkerVersion/1.0.0/` | Immutable spec & private inputs (forces replace) |
| [`takoform_worker_deployment`](resources/worker_deployment.md) | `https://edge.forms.takoform.com/forms/WorkerDeployment/1.0.0/` | `spec.versions` mutable in place; `spec.worker` forces replace |
| [`takoform_worker_endpoint`](resources/worker_endpoint.md) | `https://edge.forms.takoform.com/forms/WorkerEndpoint/1.0.0/` | Immutable spec; outputs `hostname` and `url` |
| [`takoform_worker_custom_domain`](resources/worker_custom_domain.md) | `https://edge.forms.takoform.com/forms/WorkerCustomDomain/1.0.0/` | Immutable spec; outputs `hostname` and `url` |
| [`takoform_worker_cron_trigger`](resources/worker_cron_trigger.md) | `https://edge.forms.takoform.com/forms/WorkerCronTrigger/1.0.0/` | `spec.cron` mutable in place; `spec.worker` forces replace |
| [`takoform_edge_kv_namespace`](resources/edge_kv_namespace.md) | `https://edge.forms.takoform.com/forms/EdgeKVNamespace/1.0.0/` | Identity only (empty spec) |
| [`takoform_edge_object_bucket`](resources/edge_object_bucket.md) | `https://edge.forms.takoform.com/forms/ObjectBucket/1.0.0/` | Identity only (empty spec) |
| [`takoform_at_least_once_queue`](resources/at_least_once_queue.md) | `https://edge.forms.takoform.com/forms/AtLeastOnceQueue/1.0.0/` | Spec mutable in place |
| [`takoform_queue_consumer`](resources/queue_consumer.md) | `https://edge.forms.takoform.com/forms/QueueConsumer/1.0.0/` | Tuning & `dead_letter_queue` mutable in place; `worker` & `queue` force replace |
| [`takoform_actor_namespace`](resources/actor_namespace.md) | `https://edge.forms.takoform.com/forms/ActorNamespace/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_durable_workflow`](resources/durable_workflow.md) | `https://edge.forms.takoform.com/forms/DurableWorkflow/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_sqlite_database`](resources/sqlite_database.md) | `https://edge.forms.takoform.com/forms/SQLiteDatabase/1.0.0/` | Identity only (empty spec) |
| [`takoform_sqlite_migration_set`](resources/sqlite_migration_set.md) | `https://edge.forms.takoform.com/forms/SQLiteMigrationSet/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_sqlite_migration_application`](resources/sqlite_migration_application.md) | `https://edge.forms.takoform.com/forms/SQLiteMigrationApplication/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_container`](resources/container.md) | `https://edge.forms.takoform.com/forms/Container/1.0.0/` | Spec & private inputs mutable in place |

## Importing Existing Resources

Every resource supports import by its exact Host-issued Resource UID (`id`):

```sh
tofu import takoform_module_worker.api <resource_uid>
tofu import takoform_resource.database <resource_uid>
```

The provider reads the exact resource from `GET {root}/resources/{uid}?refresh=true`,
verifies that its `form` URL matches the typed Terraform resource (or adopts the
exact `form` URL directly for `takoform_resource`), and adopts public attributes
and billing metadata into state. Secret values are never returned by the Host or
written to state on import.

## Historical published Provider 4.1.0 (`forms.takoform.com/v1`)

Provider `4.1.0` is recorded as Registry-published legacy history in the
[Provider release identity ledger](https://github.com/tako0614/terraform-provider-takoform/blob/main/release/provider-release-identities.json)
for the 17 legacy `forms.takoform.com/v1` Edge FormRefs. Existing Provider 4
workspaces remain pinned to `4.1.0` (`version = "= 4.1.0"`); the default
Provider 5 entrypoint does not speak legacy `forms.takoform.com/v1`.

### Verify historical Provider 4.1.0

```console
curl -fsS https://registry.terraform.io/v1/providers/tako0614/takoform/versions
git clone https://github.com/tako0614/terraform-provider-takoform.git
cd terraform-provider-takoform
git checkout --detach v4.1.0
```

Availability is verified, not declared by this immutable documentation.
A source tag, documentation page, or local build alone is not
Registry publication or installation evidence.

Version and migration history are kept in
[Versions and compatibility](../website/docs/versions.md), the
[v2-to-v3 guide](../release/migrations/v2-to-v3.md), and the
[publisher-set v3-to-v4 guide](../release/migrations/v3-to-v4.md).

## Native composition with other providers & multiple Hosts

AWS, Cloudflare, Kubernetes, PostgreSQL, Random, and other providers are peers,
not Takoform implementation details. You can also declare multiple
`provider "takoform" { alias = ... }` blocks pointing at independent Hosts (for
example a managed Host and a self-hosted Host) and connect typed Edge Forms,
generic [`takoform_resource`](resources/resource.md) blocks, and third-party
providers through the native OpenTofu/Terraform dependency graph using
`jsondecode(...output_json)`. See the
[multi-provider & multi-host composition example](../examples/multi-provider-composition/main.tf),
the [AWS S3 composition example](../examples/native-provider-composition/main.tf),
and [Getting Started](getting-started.md) ([日本語](ja/getting-started.md)).
