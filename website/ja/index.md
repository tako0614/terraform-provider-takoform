---
layout: home

hero:
  name: Takoform Provider
  text: HCL から exact Form を管理する
  tagline: 互換 Takoform v1 Host に対応する Terraform / OpenTofu の型付き resource
  actions:
    - theme: brand
      text: Takoform v1 入門ガイド
      link: /ja/docs/getting-started.html
    - theme: alt
      text: Provider reference (18 resources)
      link: /docs/reference.html
---

Terraform / OpenTofu の HCL を、選択した Host が公開する exact Form contract に対応させます。
他の Provider と同じ module に宣言し、HCL の参照で resource をつなげられます。

| 用途 | Provider | プロトコル | 対応する resource |
| --- | --- | --- | --- |
| 現行の source target / candidate | **5.0.0** | `takoform.com/v1` | Edge Forms `1.0.0` 18 種 |
| 非推奨の Registry 公開版 | **4.1.0** | `forms.takoform.com/v1` | Edge Form 17 種 |

通常の source build で使う Provider は **Takoform v1**（`takoform.com/v1`）を使い、
旧来の `forms.takoform.com/v1` はサポートしません。Provider 5.0.0 は
Registry 公開済みとは確認されていません。pin を変える前に[バージョンと互換性](/ja/docs/versions.html)
と exact version の readback を確認してください。Provider 4 の state は Provider 5 へ自動変換されません。
接続先、認証、Settlement、サービス実装は Host が提供します。

[Provider reference（英語）](/docs/reference.html)は全 18 種の Edge Forms `1.0.0`、
Provider 設定、Direct Login、Settlement、apply-time `privateInputs` を説明します。
Form の公開は publisher が行い、Host の対応は別に確認する必要があります。
provider-neutral な契約は[Host API ドキュメント](https://takoform.com/host-api/)を参照してください。
