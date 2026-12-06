# `worker-app` (Provider 5 / Takoform v1)

The repository module for deploying one ES Module Worker on a **Takoform v1**
(`takoform.com/v1`) Host with Provider `~> 5.0`.

```hcl
module "worker_app" {
  source = "github.com/tako0614/terraform-provider-takoform//modules/worker-app?ref=v5.0.0"

  name                   = "counter"
  bundle_artifact_url    = "https://artifacts.example.com/counter/v1.tar.gz"
  bundle_artifact_sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  kv_bindings            = { COUNTER = takoform_edge_kv_namespace.counter.id }
  endpoint               = true
}

output "worker_url" {
  value = module.worker_app.url
}
```

## What it assembles

| Resource | Role | Roll-forward behavior |
| --- | --- | --- |
| `takoform_module_worker` | Stable logical identity | Stable `var.name` across deploys |
| `takoform_worker_bundle` | Immutable code artifact (`spec.artifact`) | Content-derived name + `create_before_destroy = true` |
| `takoform_worker_version` | Immutable version, handlers, bindings, vars | Spec-fingerprint name + `create_before_destroy = true` |
| `takoform_worker_deployment` | Traffic weighting (`10000`) | Updated in place to point at the new `WorkerVersion` UID |
| `takoform_worker_endpoint` | Optional Host-assigned HTTPS origin | Created when `endpoint = true`; exports `hostname` and `url` |

## Zero-downtime roll-forward

`WorkerBundle` and `WorkerVersion` are immutable Forms whose specs force
replacement. By deriving distinct revision names from the artifact SHA-256 and
version spec fingerprint and enabling `create_before_destroy = true`, OpenTofu
and Terraform roll forward in the safe order:

```text
create new WorkerBundle -> create new WorkerVersion -> update WorkerDeployment in place
-> destroy old WorkerVersion -> destroy old WorkerBundle
```

## Secrets and Settlement

- Put only non-secret configuration in `vars` (encoded to `spec.vars_json`).
  Declare secret names in `required_sensitive_vars` and pass secret values via
  the provider's `runtime_inputs` and `runtime_input_nonce` (optionally setting
  `private_input_nonce` on the module to rotate secrets).
- Pass `offering_id`, `offering_revision`, and `allowance_id` only for a paid
  `ModuleWorker` Offering if overriding provider defaults. Child resources
  bound to `free` Offerings omit `allowance_id`.
