# Takoform Provider を使う

Terraform / OpenTofu の HCL から、互換 Host が公開する exact Form を管理します。
Host の接続先、認証情報、Settlement、サービスの実装は選択した Host が提供します。

## 利用する版を選ぶ

| 用途 | Provider | プロトコル | 対応する resource |
| --- | --- | --- | --- |
| 現行の source target / candidate | **5.0.0** | `takoform.com/v1` | Edge Forms `1.0.0` 18 種 |
| 非推奨の Registry 公開版 | **4.1.0** | `forms.takoform.com/v1` | 旧 Edge Form 17 種 |

通常の source build で使う Provider は **Takoform v1**（`takoform.com/v1`）です。
旧来の `forms.takoform.com/v1` client は非推奨で、default entrypoint では
サポートされません。4.1.0 の Registry 公開は
[release identity ledger](https://github.com/tako0614/terraform-provider-takoform/blob/main/release/provider-release-identities.json)
に記録されています。Provider 5.0.0 は source target で、Registry 公開済みとは確認されていません。
インストール前に公開一覧と exact version の readback を確認してください。
**Provider 4 の state は Provider 5 へ自動変換されません。**

## 現行の source path: Provider 5 (Takoform v1)

[入門ガイド](/ja/docs/getting-started.html) または
[Provider reference（英語）](/docs/reference.html) に、`takoform.com/v1` の
Provider 設定、Direct Login、Settlement、apply-time `privateInputs`、
Resource UID による import、および全 18 種の Edge Forms `1.0.0` をまとめています。
Host は `takoform.com/v1` と exact Edge Form `1.0.0` URL に独立して対応している必要があります。

## 非推奨の Registry 公開版 Provider 4.1.0

Provider 4.1.0 は既存の `forms.takoform.com/v1` workspace 向けの Registry 公開済み
履歴（`version = "= 4.1.0"`）として残っています。この旧版は default Provider 5
entrypoint ではサポートされません。

## Resource reference {#resource-reference}

[Provider reference（英語）](/docs/reference.html#resource-reference) と 18 種の個別ページは
`takoform.com/v1` 向けの **Edge Forms `1.0.0` 全 18 種**を説明します。

更新前には[バージョンと互換性](/ja/docs/versions.html)と
[v3-to-v4 migration（英語）](/release/migrations/v3-to-v4.html)を確認してください。
実行可能な検証は[Conformance（英語）](/conformance/)、provider-neutral な契約は
[Host API ドキュメント](https://takoform.com/host-api/)にあります。

AWS resource と組み合わせる場合は
[native provider composition](/examples/native-provider-composition/main.tf) を参照してください。
各 Provider の source、認証情報、state は独立しています。
