# Current Host API v2 source reference (Provider 5)

The default source-built Provider is the current Host API v2 implementation.
Provider 5.0.0 is its source target/candidate and supports fresh installs; it
maps eighteen exact published Edge Form URLs from the `takoform-forms`
publisher to Terraform/OpenTofu resources and never negotiates or falls back
to v1. Provider 5.0.0 is not proven Registry-published: check the live listing
and exact-version readback before installing or pinning it. Registry-published
Provider 4.1.0 is a deprecated legacy v1 client and is unsupported by the
default Provider 5 entrypoint. A compatible Host must independently advertise
support for each exact Form before use. Provider release status and Host API
support are independent.

The provider-neutral Host API contract is owned by the
[Host API v2 specification](https://github.com/tako0614/takoform/blob/main/spec/host-api/v2/README.md)
and its [HTTP contract](https://github.com/tako0614/takoform/blob/main/spec/host-api/v2/http.md).
The Provider's [v2 protocol identifiers](https://github.com/tako0614/terraform-provider-takoform/blob/main/internal/hostv2/types.go)
and [HTTP client](https://github.com/tako0614/terraform-provider-takoform/blob/main/internal/hostv2/client.go)
implement that contract; they do not establish that a particular Host
implements or supports it.

The mounted Terraform/OpenTofu resource type names are
`takoform_module_worker`, `takoform_worker_bundle`, `takoform_static_asset_bundle`,
`takoform_container`,
`takoform_worker_version`, `takoform_worker_deployment`,
`takoform_worker_endpoint`, `takoform_worker_custom_domain`,
`takoform_worker_cron_trigger`,
`takoform_actor_namespace`, `takoform_durable_workflow`,
`takoform_edge_kv_namespace`, `takoform_edge_object_bucket`,
`takoform_sqlite_database`, `takoform_sqlite_migration_set`,
`takoform_sqlite_migration_application`, `takoform_at_least_once_queue`,
and `takoform_queue_consumer`. Their HCL `spec` object is typed per exact Form;
the four empty-spec Forms omit that attribute. Artifact Forms carry typed
`artifact.url` and `artifact.sha256` inputs. This Provider forwards those
identities; it neither publishes artifact bytes nor grants the Host permission
to fetch arbitrary sources. WorkerVersion's arbitrary public `vars` value is
authored as `spec.vars_json`, validated as strict JSON by the exact Form codec.

ActorNamespace and DurableWorkflow require `spec.worker.resource_uid` for the
ModuleWorker and `spec.class_name` for its named export. A compatible Host
controls class readiness and resource lifecycle.

| Terraform resource | Exact publisher Form URL |
| --- | --- |
| `takoform_module_worker` | [ModuleWorker 0.3.0](https://edge.forms.takoform.com/forms/ModuleWorker/0.3.0/) |
| `takoform_worker_bundle` | [WorkerBundle 0.2.0](https://edge.forms.takoform.com/forms/WorkerBundle/0.2.0/) |
| `takoform_static_asset_bundle` | [StaticAssetBundle 0.2.0](https://edge.forms.takoform.com/forms/StaticAssetBundle/0.2.0/) |
| `takoform_container` | [Container 0.2.0](https://edge.forms.takoform.com/forms/Container/0.2.0/) |
| `takoform_worker_version` | [WorkerVersion 0.5.0](https://edge.forms.takoform.com/forms/WorkerVersion/0.5.0/) |
| `takoform_worker_deployment` | [WorkerDeployment 0.4.0](https://edge.forms.takoform.com/forms/WorkerDeployment/0.4.0/) |
| `takoform_worker_endpoint` | [WorkerEndpoint 0.3.0](https://edge.forms.takoform.com/forms/WorkerEndpoint/0.3.0/) |
| `takoform_worker_custom_domain` | [WorkerCustomDomain 0.3.0](https://edge.forms.takoform.com/forms/WorkerCustomDomain/0.3.0/) |
| `takoform_worker_cron_trigger` | [WorkerCronTrigger 0.3.0](https://edge.forms.takoform.com/forms/WorkerCronTrigger/0.3.0/) |
| `takoform_actor_namespace` | [ActorNamespace 0.3.0](https://edge.forms.takoform.com/forms/ActorNamespace/0.3.0/) |
| `takoform_durable_workflow` | [DurableWorkflow 0.3.0](https://edge.forms.takoform.com/forms/DurableWorkflow/0.3.0/) |
| `takoform_edge_kv_namespace` | [EdgeKVNamespace 0.2.0](https://edge.forms.takoform.com/forms/EdgeKVNamespace/0.2.0/) |
| `takoform_edge_object_bucket` | [ObjectBucket 0.2.0](https://edge.forms.takoform.com/forms/ObjectBucket/0.2.0/) |
| `takoform_sqlite_database` | [SQLiteDatabase 0.2.0](https://edge.forms.takoform.com/forms/SQLiteDatabase/0.2.0/) |
| `takoform_sqlite_migration_set` | [SQLiteMigrationSet 0.2.0](https://edge.forms.takoform.com/forms/SQLiteMigrationSet/0.2.0/) |
| `takoform_sqlite_migration_application` | [SQLiteMigrationApplication 0.2.0](https://edge.forms.takoform.com/forms/SQLiteMigrationApplication/0.2.0/) |
| `takoform_at_least_once_queue` | [AtLeastOnceQueue 0.2.0](https://edge.forms.takoform.com/forms/AtLeastOnceQueue/0.2.0/) |
| `takoform_queue_consumer` | [QueueConsumer 0.3.0](https://edge.forms.takoform.com/forms/QueueConsumer/0.3.0/) |

### Example: Worker identity and deployment relationships

Resource references use exact Host-assigned UIDs, not name lookup. These
references let Terraform order the resources and pass those UIDs to the
Provider:

```hcl
resource "takoform_module_worker" "api" {
  name = "api"
}

resource "takoform_worker_bundle" "api" {
  name = "api-bundle"
  spec = {
    artifact = {
      url    = var.bundle_url
      sha256 = var.bundle_sha256
    }
  }
}

resource "takoform_worker_version" "api" {
  name = "api-v1"
  spec = {
    worker   = { resource_uid = takoform_module_worker.api.uid }
    bundle   = { resource_uid = takoform_worker_bundle.api.uid }
    handlers = ["fetch"]
  }
}

resource "takoform_worker_deployment" "api" {
  name = "api-live"
  spec = {
    worker = { resource_uid = takoform_module_worker.api.uid }
    versions = [{
      worker_version = { resource_uid = takoform_worker_version.api.uid }
      weight         = 10000
    }]
  }
}

resource "takoform_worker_endpoint" "api" {
  depends_on = [takoform_worker_deployment.api]
  name = "api-endpoint"
  spec = {
    worker = { resource_uid = takoform_module_worker.api.uid }
  }
}
```

`bundle_url` and `bundle_sha256` must identify the same artifact; the example
does not publish or upload it. The Host assigns and returns the worker UID.
The deployment references the worker and version. The endpoint references the
worker and depends on the deployment because the Host requires an active
deployment before creating its HTTPS route.

Read the assigned address as `takoform_worker_endpoint.api.url`. It is a
computed HTTPS URL read from this exact Endpoint's Host output after the
Provider verifies the canonical hostname and URL. The address remains stable
for the same Resource UID. An assigned address does not prove app readiness.

For a customer-managed DNS name on a compatible Host, use
`takoform_worker_custom_domain` with the Worker UID in the same Space.

```hcl
resource "takoform_worker_custom_domain" "api" {
  name = "api-domain"
  spec = {
    hostname = var.api_hostname
    worker   = { resource_uid = takoform_module_worker.api.uid }
  }
  depends_on = [takoform_worker_deployment.api]
}
```

The Provider sends the lowercase name without a final dot and preserves the
configured spelling in `spec.hostname`. The computed `hostname` and `url`
come from the verified output for this Attachment UID. Changing the canonical
hostname or Worker UID requires replacement. The Host verifies DNS control and
manages TLS and routing. The existence of an output does not establish
readiness or a successful application response.

For a static-only WorkerVersion on the same Worker, attach the StaticAssetBundle
by its UID and set `handlers = []` and `run_worker_first = false`:

```hcl
resource "takoform_static_asset_bundle" "site" {
  name = "site-assets"
  spec = {
    artifact = {
      url    = var.asset_manifest_url
      sha256 = var.asset_manifest_sha256
    }
  }
}

resource "takoform_worker_version" "site" {
  name = "site-v1"
  spec = {
    worker   = { resource_uid = takoform_module_worker.api.uid }
    handlers = []
    assets = {
      bundle             = { resource_uid = takoform_static_asset_bundle.site.uid }
      run_worker_first   = false
      not_found_handling = "none"
    }
  }
}
```

The manifest URL and digest are immutable on that StaticAssetBundle. Use a new
bundle and a new WorkerVersion when the manifest changes. The WorkerVersion
owns serving policy, and the WorkerDeployment selects the version to serve.

For a queue relationship, `takoform_queue_consumer.spec.queue` and `.worker`
also take exact UIDs:

```hcl
resource "takoform_at_least_once_queue" "events" {
  name = "events"
  spec = { message_retention_seconds = 86400 }
}

resource "takoform_queue_consumer" "events" {
  name = "events-consumer"
  spec = {
    queue                     = { resource_uid = takoform_at_least_once_queue.events.uid }
    worker                    = { resource_uid = takoform_module_worker.api.uid }
    max_batch_size            = 10
    max_batch_timeout_seconds = 5
    max_concurrency           = 1
    max_retries               = 3
    retry_delay_seconds       = 10
  }
}
```

## Build and load a local plugin

Use a fresh evaluation module, separate from existing v4 state. From this
repository root, build the default v2 plugin into an absolute directory:

```console
PROVIDER_DEV_DIR="$(mktemp -d)"
go build -ldflags="-X main.version=5.0.0-dev" \
  -o "$PROVIDER_DEV_DIR/terraform-provider-takoform" .
```

Create a CLI configuration file at `$PROVIDER_DEV_DIR/dev.tfrc`, replacing
`/absolute/provider-dev-dir` with that directory's actual path:

```hcl
provider_installation {
  dev_overrides {
    "registry.terraform.io/tako0614/takoform" = "/absolute/provider-dev-dir"
  }
  direct {}
}
```

In the fresh module, declare the canonical Provider source in
`required_providers`, add the v5 configuration below, and declare any referenced
root variables. Run CLI commands with this override explicitly selected:

```console
TF_CLI_CONFIG_FILE="$PROVIDER_DEV_DIR/dev.tfrc" tofu providers schema -json
TF_CLI_CONFIG_FILE="$PROVIDER_DEV_DIR/dev.tfrc" tofu validate
```

Use `terraform` in place of `tofu` for Terraform. These commands load the
local plugin; schema inspection does not contact a Host. The CLI's development
override warning is expected. In a minimal module using only this Provider and
local state, skip `init` for this evaluation: it still tries to select a
published Registry version. If other Providers, modules, or a remote backend
need initialization, initialize them separately according to their own
requirements. See the [OpenTofu CLI configuration](https://opentofu.org/docs/cli/config/config-file/)
and [Terraform development override documentation](https://developer.hashicorp.com/terraform/plugin/debugging).

After initializing custody and supplying a compatible Host, use the same CLI
configuration to review `tofu plan`. Applying changes the selected Host.
Keep the override scoped to this evaluation; omit `TF_CLI_CONFIG_FILE` when
returning to ordinary Registry installation. A development build is not a
signed release, a Registry package, or Host support evidence.

## Host credential input

Supply the Host bearer through `TAKOFORM_TOKEN` in the Provider process
environment and omit `token` from HCL. This works with an execution owner's
declared credential delivery without putting the value in source or a root
variable. The Provider reads this environment value once during Configure;
it does not enroll a principal, discover credentials, or refresh a token.
Each Plan and Apply process must receive a valid credential for the selected
Host. Never put its value in command arguments, checked-in files, or logs.

An explicit, known, nonempty `token` attribute takes precedence over the
environment. An explicitly empty or unknown attribute is rejected rather than
replaced by the environment. Missing or empty environment credentials are
also rejected before the intent store is opened. Environment defaults are
process-wide: Provider aliases for different principals need their own
explicit credentials or separate execution environments. `store_id` is not
proof of principal identity.

Provider 5 does not consume `TAKOFORM_TOKEN_FILE` or expose `token_file`.
The deprecated Provider 4 rotating-file configuration is a separate contract.
No v1 configuration fallback or Host API negotiation is introduced here.

## Intent-store custody before resource planning

Select exactly one intent-store mode. In local mode, a caller must initialize
one private, absolute-path store for one fixed management scope and exact Host
API root. The store is an execution-owner durability obligation; do not put it
in an ephemeral directory that disappears between plans, applies, refreshes,
or process restarts.

```sh
"$PROVIDER_DEV_DIR/terraform-provider-takoform" intent-store-init \
  --path "$INTENT_STORE_PATH" \
  --store-id "$CALLER_SCOPE_ID" \
  --host-api "https://host.example/apis/forms.takoform.com/v2"
```

A locally built Provider binary exposes this subcommand, so initializing a
store does not require the Go source tree. From a source checkout,
`go run ./cmd/intent-store-init` accepts the same flags. Neither invocation
installs the Provider through the Terraform Registry.

The tool refuses mismatched or nonempty unbound stores. `store-id` is a fixed
local label, **not** authentication or proof that a rotated bearer token has
the same Host principal. The execution owner must retain the store and the
actual Host principal/authorization continuity. Loss, corruption, a changed
path/root/ID, or an unresolved claim stops mutation; it does not silently
create a replacement store.

```hcl
provider "takoform" {
  endpoint      = "https://host.example"
  host_api_root = "https://host.example/apis/forms.takoform.com/v2"
  store_path    = var.absolute_private_store_path
  store_id      = var.fixed_caller_scope_id
  space         = "prod"
}

resource "takoform_worker_endpoint" "api" {
  name = "api"
  spec = {
    worker = { resource_uid = var.existing_worker_uid }
  }
}
```

For remote mode, set `intent_store_slot` instead of `store_path`. This is an
opaque slot name, not a path or credential. It is usable only when the
Runner/OpenTofu execution environment explicitly grants the Provider generic
private-file access for that exact slot. The Provider does not provision this
capability, and no runtime default Cloud mount or ambient authentication is
implied. The [snapshot backend note](/docs/provider-private-snapshot-backend.md)
documents the Runner descriptor inputs, conditional snapshot commits, and
receipt handling. For example, with `runner_private_slot` supplied by that
explicitly capable environment:

```hcl
provider "takoform" {
  endpoint          = "https://host.example"
  host_api_root     = "https://host.example/apis/forms.takoform.com/v2"
  intent_store_slot = var.runner_private_slot
  store_id          = var.fixed_caller_scope_id
  space             = "prod"
}
```

Exactly one of `store_path` and `intent_store_slot` must be configured. During
Configure, before resource planning, remote mode reads the selected private
slot and conditionally initializes an absent slot with an empty snapshot bound
to the same `store_id` and exact `host_api_root`; this is private-store traffic,
not a Host API request. A concurrent initializer is accepted only if the
winning snapshot has that exact binding. Malformed, mismatched, or unresolved
storage state is refused before Host mutation. Local mode instead opens the
already initialized path and makes no HTTP request. Both modes use the same
intent-store rules described in the [journal implementation note](/docs/host-v2-intent-journal.md).

Before any Host mutation, the journal must have an exact acknowledged durable
snapshot commit. If a commit acknowledgement is lost or unknown, the Provider
checks only that exact commit; it proceeds only on an exact receipt and refuses
to mutate while the outcome remains unresolved. This storage acknowledgement
is separate from acknowledgement of the Host mutation itself.

Each resource validates state and custody before v2 discovery. Discovery's
`baseUrl` must equal `host_api_root` exactly.
The Host's authorized exact Form support and Offering policy are checked for
a new Create. If Offerings are advertised, set both `offering_id` and
`offering_revision`; otherwise omit both. There is no default Offering.

## Recovery and private inputs

Each Create/Update/Delete durably records the original public request,
idempotency key, first-send time, and advertised replay window before its
first Host mutation. The store excludes bearer credentials and private-input
values. Once an Operation is acknowledged, the Provider follows that exact
Operation and reads the exact Resource UID before settling state. An accepted
ACK whose Terraform state was lost can be reconstructed by those two reads
without a second mutation. A pre-ACK claim with no Operation ID is deliberately
halted: neither a new key nor automatic replay or name-based adoption is
authorized. A failed accepted Resource keeps its UID and name reservation;
recovery is an explicit same-UID Update or Delete. Delete releases state only
after terminal success and an exact UID 404 or valid 410 deletion marker.

The v2 state schema is version 2. v0/v1 state upgrade is an explicit refusal
before HTTP. A fresh UID import uses the configured Space and requires an
authorized exact-UID Resource GET with matching Host root, Form, Space, UID,
name, and generation before the store binds it. Import does not synthesize a
Create, Operation, or prior private input. Do not use import as an automatic
orphan-adoption or legacy-state migration path.

For `required_sensitive_vars`, supply the exact Space/name/input-name map
to the Provider process at Apply or same-Operation continuation. Use
`TAKOFORM_V2_PRIVATE_INPUTS_JSON` for WorkerVersion 0.5.0 or
`TAKOFORM_V2_CONTAINER_PRIVATE_INPUTS_JSON` for Container 0.2.0. Key the
Container map by the exact Host API root and store ID before Space and name. See
[the private-input source note](/docs/private-input-source-v2.md).

For a Runner that supplies a sensitive ephemeral root variable, configure
`runtime_inputs` with an exact default `space`, `runtime_input_resource`, and
a plan-stable `runtime_input_nonce`. The omitted `runtime_input_form_url`
selects WorkerVersion 0.5.0. Container requires the exact
`https://edge.forms.takoform.com/forms/Container/0.2.0/` URL. Supply an empty
map at Plan and provide the values only through the ephemeral variable at
Apply or to continue the original Operation. Use one source for each selected
Form. Separate Provider aliases can use sources for different Forms in the
same run.

Keep values out of `spec`, ordinary HCL variables, saved plans, state, journal
and diagnostics. Fresh Create requires the full declared map. Container Update
may omit the map when retaining or removing declared names. Adding names or
replacing values requires the whole new map. A `waiting_input` Operation
requires the whole original map against that exact Operation. For Container,
refresh observes the Operation. To continue it, Apply the original public
configuration with its original private inputs.

### Container 0.2.0

```hcl
resource "takoform_container" "service" {
  name = "private-service"
  spec = {
    image                   = var.service_image_digest_reference
    http_port               = 8080
    health_path             = "/health"
    workload_revision       = var.service_revision
    environment             = { APP_MODE = "local" }
    required_sensitive_vars = ["API_TOKEN"]
    outbound_internet       = false
  }
}
```

The Host owns the image pull, readiness, private HTTP route, and egress
enforcement. This mapping manages a standalone Container resource. Binding
Container 0.2.0 requires an exact WorkerVersion Form that declares this target,
such as WorkerVersion 0.8.0. The current Provider mounts WorkerVersion 0.5.0.

This source and its local fixture tests do not establish a normal Takosumi
Runner's store initialization, persistent filesystem custody, private-input
delivery, live Host conformance, artifact availability, Provider release, or
GA readiness. Those require their separate owning integrations and evidence.
