---
layout: home

hero:
  name: Takoform Provider
  text: Manage exact Forms from HCL.
  tagline: Typed Terraform and OpenTofu resources for any compatible Takoform v1 Host.
  actions:
    - theme: brand
      text: Get started (Takoform v1)
      link: /docs/getting-started.html
    - theme: alt
      text: Provider reference (18 resources)
      link: /docs/reference.html
---

Takoform Provider connects ordinary Terraform/OpenTofu configuration to exact
Form contracts served by your Host. Use it beside other Providers and connect
resources through the HCL dependency graph.

| Use | Provider | Protocol | Resources |
| --- | --- | --- | --- |
| Current source target / candidate | **5.0.0** | `takoform.com/v1` | 18 exact Edge Forms `1.0.0` |
| Deprecated Registry release | **4.1.0** | `forms.takoform.com/v1` | 17 exact Edge Forms |

The default source-built Provider speaks **Takoform v1** (`takoform.com/v1`)
and does not support legacy `forms.takoform.com/v1`. Provider 5.0.0 is not
proven Registry-published; check [Versions and
compatibility](/docs/versions.html) and exact-version readback before changing
a pin. Provider 4 state is not automatically translated to Provider 5. The
Host supplies its endpoint, authentication, settlement, and implementation.

The [Provider reference](/docs/reference.html) documents all 18 Edge Forms
`1.0.0`, provider configuration, Direct Login, Settlement, and apply-time
`privateInputs`. Form publication belongs to its publisher; Host support must
be verified separately. For the provider-neutral contract, read the
[Host API documentation](https://takoform.com/en/host-api/).
