English | [日本語](/ja/docs/getting-started.md)

# Getting Started with Takoform v1

This guide walks through configuring the Takoform OpenTofu/Terraform provider
against a compatible **Takoform v1** (`takoform.com/v1`) Host and creating your
first Edge Form `1.0.0` resources.

## Prerequisites

- OpenTofu (`>= 1.8`) or Terraform (`>= 1.8`).
- A compatible Takoform v1 Host endpoint (advertising `api: "takoform.com/v1"`
  at `/.well-known/takoform`).
- A Bearer token for that Host (for example obtained via Direct Login
  `POST {root}/login` or your Host's `/account` portal).
- If the Host enables Settlement with paid Offerings, an active Allowance ID
  (`TAKOFORM_ALLOWANCE_ID` or `settlement_allowance_id`).

## 1. Declare the Provider

Always use the exact Registry source address
`registry.terraform.io/tako0614/takoform`:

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
  # Or set TAKOFORM_ENDPOINT and TAKOFORM_TOKEN in the environment.
  endpoint = var.takoform_endpoint
}

variable "takoform_endpoint" {
  type = string
}

resource "takoform_module_worker" "app" {
  name = "hello-worker"
}

resource "takoform_edge_kv_namespace" "kv" {
  name = "hello-kv"
}

output "worker_uid" {
  value = takoform_module_worker.app.id
}

output "kv_uid" {
  value = takoform_edge_kv_namespace.kv.id
}
```

For local loopback testing against a Host listening on plain HTTP (such as
`http://127.0.0.1:8787`), set `allow_insecure_loopback = true` on the provider
block.

## 2. Initialize, Plan, and Apply

```sh
export TAKOFORM_TOKEN="<bearer-token>"
# Optional, if your Host uses Settlement with paid Offerings:
# export TAKOFORM_ALLOWANCE_ID="<allowance-id>"

tofu init
tofu plan -var="takoform_endpoint=https://host.example"
tofu apply -var="takoform_endpoint=https://host.example"
```

Use `terraform` in place of `tofu` if you prefer Terraform.

## 3. Supply Secrets Safely

For [`takoform_worker_version`](/docs/resources/worker_version.md) and
[`takoform_container`](/docs/resources/container.md), declare only secret **names**
in `spec.required_sensitive_vars` and pass secret **values** through the
provider's `runtime_inputs` map with a `runtime_input_nonce`:

```sh
NONCE="$(openssl rand -base64 16 | tr '+/' '-_' | tr -d '=')"
```

Secret values are sent directly to the Host via `privateInputs`, never stored
in Terraform/OpenTofu state, and redacted from diagnostics.

## 4. Import Existing Resources

Import any existing Takoform v1 Resource using its exact Host-issued Resource
UID:

```sh
tofu import takoform_module_worker.app <resource_uid>
```

## 5. Any Third-Party Form & Multi-Host Composition

You are not limited to the 18 typed Edge Forms `1.0.0`. Use
[`takoform_resource`](/docs/resources/resource.md) to manage **any** Takoform v1 Form
advertised by a Host, and declare multiple `provider "takoform" { alias = ... }`
blocks alongside standard OpenTofu/Terraform providers (`aws`, `cloudflare`,
`random`, etc.):

```hcl
resource "takoform_resource" "database" {
  form = "https://db.forms.example/forms/PostgresDatabase/1.0.0/"
  name = "orders-db"

  spec_json = jsonencode({
    engine    = "postgres"
    storageGb = 20
  })
}
```

See the [multi-provider composition example](/examples/multi-provider-composition/main.tf)
for a complete multi-Host + multi-provider walkthrough.

## Next Steps

- See the full [Provider Reference](/docs/reference.md) for all provider options,
  Direct Login, Settlement, generic [`takoform_resource`](/docs/resources/resource.md),
  and the complete list of all 18 Edge Forms `1.0.0`.
