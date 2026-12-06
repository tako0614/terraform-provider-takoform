# Takoform Provider

Manage exact Takoform Forms with ordinary Terraform or OpenTofu HCL. The
Provider maps typed resources to a compatible Host's contracts; the Host runs
the service. Declare it beside AWS, Cloudflare, Random, or other Providers
and connect resources through the normal HCL dependency graph.

## Current path: Takoform v1 (`takoform.com/v1`)

| Version | Protocol | Resource mappings | Start here |
| --- | --- | --- | --- |
| **5.0.0**, source target / candidate | `takoform.com/v1` | 18 exact Edge Forms `1.0.0` + generic [`takoform_resource`](docs/resources/resource.md) | [Provider reference](docs/index.md) · [Getting started](docs/getting-started.md) · [日本語](docs/ja/getting-started.md) |
| **4.1.0**, Registry-published legacy | `forms.takoform.com/v1` | 17 legacy Edge Forms | [Versions and compatibility](website/docs/versions.md) |

The default source-built Provider speaks **Takoform v1** (`takoform.com/v1`),
registers all **18 exact Edge Forms `1.0.0`** from
`github.com/tako0614/takoform-forms`, and provides the generic
[`takoform_resource`](docs/resources/resource.md) for managing **any** Takoform
v1 Form advertised by a compatible Host — including third-party Forms and
multi-Host (`alias`) composition alongside AWS, Cloudflare, Random, or other
OpenTofu/Terraform providers. Legacy `forms.takoform.com/v1` and
Registry Provider 4.1.0 are deprecated; the default Provider 5 entrypoint does
not support legacy `forms.takoform.com/v1`. The 5.0.0 descriptor is a source
target, not Registry installation evidence. Provider 4.1.0 remains a published
release; Provider and Host API release status are independent. **Provider 4
state is not automatically translated to Provider 5.** Keep an existing v4
workspace on v4 unless a separate migration is planned and verified.

## Quick start: Provider 5 (Takoform v1)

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
  # Supply credentials via TAKOFORM_TOKEN or TAKOFORM_TOKEN_FILE.
  # Optional Settlement Allowance fallback via TAKOFORM_ALLOWANCE_ID or settlement_allowance_id.
}

resource "takoform_module_worker" "api" {
  name = "api"
}

resource "takoform_edge_kv_namespace" "cache" {
  name = "api-cache"
}
```

To evaluate the current source build locally before Registry installation is
verified:

```console
PROVIDER_DEV_DIR="$(mktemp -d)"
go build -ldflags="-X main.version=5.0.0-dev" \
  -o "$PROVIDER_DEV_DIR/terraform-provider-takoform" .
go run ./cmd/terraform-provider-takoform-v1 -version
```

See the [Provider reference](docs/index.md) for all provider configuration
attributes (`endpoint`, `host_api_root`, `token`, `token_file`,
`settlement_allowance_id`, `runtime_input_nonce`, `runtime_inputs`,
`allow_insecure_loopback`), Direct Login / `/account`, Settlement, apply-time
`privateInputs`, import by exact Resource UID, generic
[`takoform_resource`](docs/resources/resource.md) for arbitrary third-party
Forms, and all 18 Edge Forms `1.0.0` resource pages. Check the
[Registry listing](https://registry.terraform.io/providers/tako0614/takoform/latest)
and exact-version readback before treating Provider 5.0.0 as published.

## Multi-Host and Multi-Provider Composition

Declare multiple `provider "takoform" { alias = ... }` blocks to target
independent Hosts (such as a managed Host and a self-hosted Host) and compose
typed Edge Forms, generic [`takoform_resource`](docs/resources/resource.md)
third-party Forms, and standard OpenTofu/Terraform providers in one dependency
graph:

- [Multi-host & multi-provider composition example](examples/multi-provider-composition/main.tf)
  (aliased `takoform` Hosts + `aws` + `cloudflare` + `random`)
- [AWS S3 composition example](examples/native-provider-composition/main.tf)
- [Random + Takoform example](examples/getting-started/main.tf)

## Legacy: Registry Provider 4.1.0 (deprecated)

Provider `4.1.0` is published on the Terraform Registry for existing
`forms.takoform.com/v1` workspaces (`version = "= 4.1.0"`). It is unsupported
by the default source-built Provider 5 entrypoint.

## References and ownership

- [Provider reference](docs/index.md): Takoform v1 (`takoform.com/v1`) provider configuration, generic [`takoform_resource`](docs/resources/resource.md), and all 18 Edge Forms `1.0.0` resource pages.
- [Getting started](docs/getting-started.md) ([日本語](docs/ja/getting-started.md)): step-by-step Takoform v1 walkthrough.
- [Versions and compatibility](website/docs/versions.md): release evidence and migration history.
- [Host API documentation](https://takoform.com/en/host-api/): the separate provider-neutral API authority.
- [Edge Forms publisher](https://github.com/tako0614/takoform-forms): Form definitions and publication.
- [Conformance](conformance/README.md): executable checks and their coverage limits.
- [Source boundary inventory](docs/source-boundary-inventory.md): current entrypoints and retained extraction history.

Provider versions, Form definitions, and Host support are independent. A
Provider release does not publish Forms or grant Host support. This Provider
selects exact Forms from `tako0614/takoform-forms`; other Providers keep their
own source, version, credentials, resources, and state.

<!-- current-generation:begin -->

The default source-built Provider uses Takoform v1 (`takoform.com/v1`) for all 18 Edge Forms `1.0.0`. Provider `5.0.0` is a source target/candidate, not Registry publication evidence. The latest Registry-published Provider is `4.1.0`; Provider 4.1.0 remains published legacy `forms.takoform.com/v1` history with the 17 Forms selected from `tako0614/takoform-forms`. The default Provider 5 entrypoint does not support legacy `forms.takoform.com/v1`. Provider release and Host API support are independent. See [Versions and compatibility](website/docs/versions.md).

<!-- current-generation:end -->

## Development

Install dependencies with `bun install --frozen-lockfile`. The complete,
read-only repository gate requires Git, Go/gofmt, Node, Terraform, and OpenTofu:

```console
bun run check
```

These commands are read-only.

The worker-authoring matrix inside that gate uses an explicitly tagged,
retained-v1 plugin and the stable-v1 reference Host as legacy regression
coverage. The reference Host serves no application traffic.

Documentation projections are refreshed explicitly with
`bun run sync:website-docs`, `bun run sync:website-spec`, and
`bun run website:build`. The build preserves immutable published bytes.
See [website maintenance](website/README.md) before editing generated pages.

## License

MIT
