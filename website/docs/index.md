# Use Takoform Provider

Manage exact Takoform Forms from Terraform or OpenTofu. A compatible Host
provides the endpoint, authentication, settlement, and service implementation.

## Choose your version

| Use | Provider | Protocol | Resource mappings |
| --- | --- | --- | --- |
| Current source target / candidate | **5.0.0** | `takoform.com/v1` | 18 exact Edge Forms `1.0.0` |
| Deprecated Registry release | **4.1.0** | `forms.takoform.com/v1` | 17 legacy Edge Forms |

The default source-built Provider speaks **Takoform v1** (`takoform.com/v1`);
the legacy `forms.takoform.com/v1` client is deprecated and unsupported by that
entrypoint. The [release identity
ledger](https://github.com/tako0614/terraform-provider-takoform/blob/main/release/provider-release-identities.json)
records the verified 4.1.0 Registry publication. Provider 5.0.0 is a source
target, not proven Registry-published: check the live listing and exact-version
readback before installation. **Provider 4 state is not automatically
translated to Provider 5.**

## Current path: Provider 5 (Takoform v1)

Start with [Getting started](/docs/getting-started.html) or the full
[Provider reference](/docs/reference.html) for the `takoform.com/v1` provider
configuration, Direct Login, Settlement, apply-time `privateInputs`, import by
Resource UID, and all 18 Edge Forms `1.0.0`. The Host must independently
support `takoform.com/v1` and each exact Edge Form `1.0.0` URL.

## Deprecated published Provider 4.1.0

Provider 4.1.0 remains published Registry history for retained
`forms.takoform.com/v1` workspaces (`version = "= 4.1.0"`). This legacy line is
unsupported by the default Provider 5 entrypoint.

## Resource reference {#resource-reference}

The [Provider reference](/docs/reference.html#resource-reference) and its
eighteen resource pages document all **18 Edge Forms `1.0.0`** on
`takoform.com/v1`.

For migration and release evidence, see [Versions and compatibility](/docs/versions.html),
the [v3-to-v4 migration guide](/release/migrations/v3-to-v4.html), and
[Conformance](/conformance/). For provider-neutral API contracts, see the
[Host API documentation](https://takoform.com/en/host-api/).

For an AWS resource alongside Takoform, see [native provider composition](/examples/native-provider-composition/main.tf).
Each Provider keeps its own source, credentials, and state.
