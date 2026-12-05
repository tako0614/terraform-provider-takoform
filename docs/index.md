---
page_title: "Takoform Provider"
description: |-
  Manage all 18 Takoform Edge Forms 1.0.0 on any compatible Takoform v1 (takoform.com/v1) Host with Terraform or OpenTofu.
---

# Takoform Provider

The Takoform provider (`registry.terraform.io/tako0614/takoform`) manages typed
OpenTofu and Terraform resources against any compatible **Takoform v1**
(`takoform.com/v1`) Host. It exposes all **18 Edge Forms `1.0.0`** using
Terraform Plugin Protocol v6.

The Host owns runtime placement, backend provisioning, credentials, and
billing execution; the provider owns typed HCL schemas, client-side validation,
plan semantics, generation-fenced updates, import by exact Resource UID, and
state management.

## Quickstart

```hcl
terraform {
  required_providers {
    takoform = {
      source  = "registry.terraform.io/tako0614/takoform"
      version = "~> 1.0"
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

Always use the fully-qualified source address
`registry.terraform.io/tako0614/takoform` so both OpenTofu and Terraform
resolve the exact Registry namespace.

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
| `settlement_allowance_id` | String | `TAKOFORM_ALLOWANCE_ID` | Optional default Settlement Allowance ID used for paid Offerings when a resource omits `allowance_id`. |
| `runtime_input_nonce` | String | — | Optional execution-owner nonce for apply-time private inputs. Must be canonical unpadded base64url of at least 16 bytes (22–128 characters, zero trailing unused bits). Required whenever `runtime_inputs` is set. |
| `runtime_inputs` | Map of String (Sensitive) | — | Optional ephemeral secret values delivered as `privateInputs` during apply for `takoform_worker_version` and `takoform_container`. Never written to state. |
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
  - For `free` Offerings, `allowance_id` is optional. Removing `allowance_id`
    from HCL on a `free` Offering detaches it in place during update.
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

resource "takoform_edge_kv_namespace" "sessions" {
  name        = "sessions"
  offering_id = "edge-kv-standard"
  # Uses provider settlement_allowance_id unless overridden here:
  # allowance_id = "alw_override"
}
```

## Apply-Time Private Inputs (`privateInputs`)

[`takoform_worker_version`](resources/worker_version.md) and
[`takoform_container`](resources/container.md) separate public configuration
from secret runtime values:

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

## Edge Forms `1.0.0` Resource Reference (18 Resources)

All 18 resources share common lifecycle attributes (`name`, `client_reference`,
`offering_id`, `offering_revision`, `allowance_id`, `force_update`) and
read-only Host status attributes (`id`, `generation`, `confirmed_generation`,
`phase`, `observed_json`, `output_json`, `last_operation`, `last_error_code`,
`last_error_message`).

| Resource | Exact Form URL | Update Behavior |
| --- | --- | --- |
| [`takoform_module_worker`](resources/module_worker.md) | `https://edge.forms.takoform.com/forms/ModuleWorker/1.0.0/` | Identity only (empty spec) |
| [`takoform_worker_bundle`](resources/worker_bundle.md) | `https://edge.forms.takoform.com/forms/WorkerBundle/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_static_asset_bundle`](resources/static_asset_bundle.md) | `https://edge.forms.takoform.com/forms/StaticAssetBundle/1.0.0/` | Immutable spec (forces replace) |
| [`takoform_worker_version`](resources/worker_version.md) | `https://edge.forms.takoform.com/forms/WorkerVersion/1.0.0/` | Immutable spec & private inputs (forces replace) |
| [`takoform_worker_deployment`](resources/worker_deployment.md) | `https://edge.forms.takoform.com/forms/WorkerDeployment/1.0.0/` | `spec.versions` mutable in place; `spec.worker` forces replace |
| [`takoform_worker_endpoint`](resources/worker_endpoint.md) | `https://edge.forms.takoform.com/forms/WorkerEndpoint/1.0.0/` | Immutable spec; outputs `hostname` and `endpoint_url` |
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
```

The provider reads the exact resource from `GET {root}/resources/{uid}?observe=true`,
verifies that its `form` URL matches the Terraform resource type, and adopts
public attributes and billing metadata into state. Secret values are never
returned by the Host or written to state on import.

## Native Composition with Other Providers

AWS, Cloudflare, Kubernetes, PostgreSQL, Random, and other providers are
ordinary peers alongside Takoform. Declare each provider in
`required_providers` and wire outputs through the native OpenTofu/Terraform
dependency graph. See also [Getting Started](getting-started.md)
([日本語](ja/getting-started.md)).
