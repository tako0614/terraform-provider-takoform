日本語 | [English](/docs/getting-started.md)

# Takoform v1 入門ガイド

このガイドでは、**Takoform v1**（`takoform.com/v1`）互換 Host に対して
Takoform OpenTofu / Terraform Provider を設定し、Edge Forms `1.0.0` の
リソースを作成する手順を説明します。

## 事前準備

- OpenTofu（`>= 1.8`）または Terraform（`>= 1.8`）
- `/.well-known/takoform` で `api: "takoform.com/v1"` を公開する互換 Host
  の `endpoint`
- その Host の Bearer トークン（Direct Login `POST {root}/login` または
  Host の `/account` 画面などで発行したもの）
- Host が Settlement Profile で有料 Offering を提供する場合は、有効な
  Allowance ID（`TAKOFORM_ALLOWANCE_ID` または `settlement_allowance_id`）

## 1. Provider とリソースを宣言する

OpenTofu と Terraform の両方で同じ Registry を解決するため、必ず完全修飾の
`registry.terraform.io/tako0614/takoform` を指定してください。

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
  # 環境変数 TAKOFORM_ENDPOINT / TAKOFORM_TOKEN でも設定できます。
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

ローカル開発で loopback の平文 HTTP（例: `http://127.0.0.1:8787`）へ接続する
場合のみ、`allow_insecure_loopback = true` を明示的に設定してください。

## 2. 初期化・Plan・Apply

```sh
export TAKOFORM_TOKEN="<bearer-token>"
# Settlement 有効 Host で有料 Offering を使う場合（任意）:
# export TAKOFORM_ALLOWANCE_ID="<allowance-id>"

tofu init
tofu plan -var="takoform_endpoint=https://host.example"
tofu apply -var="takoform_endpoint=https://host.example"
```

Terraform を使う場合は `tofu` を `terraform` に置き換えてください。

## 3. 機密値（`privateInputs`）を安全に渡す

[`takoform_worker_version`](/docs/resources/worker_version.md) と
[`takoform_container`](/docs/resources/container.md) では、`spec.required_sensitive_vars`
に機密変数の**名前だけ**を宣言し、**値**は Provider の `runtime_inputs` と
`runtime_input_nonce`（16 バイト以上の unpadded base64url）で渡します。

```sh
NONCE="$(openssl rand -base64 16 | tr '+/' '-_' | tr -d '=')"
```

値は Host の `privateInputs` として直接送信され、Terraform / OpenTofu の
state には一切保存されません。

## 4. 既存リソースの Import

既存の Takoform v1 リソースは、Host が発行した正確な Resource UID（`id`）で
import できます。

```sh
tofu import takoform_module_worker.app <resource_uid>
```

## 5. 任意のサードパーティ Form と複数 Host / 複数 Provider の組み合わせ

組み込みの Edge Forms `1.0.0`（18 種）だけでなく、汎用の
[`takoform_resource`](/docs/resources/resource.md) を使うことで、互換 Host が
サポートする**任意の Takoform v1 Form**（サードパーティ製 Form を含む）を
管理できます。また、複数の `provider "takoform" { alias = ... }`（例:
クラウド Host とセルフホスト Host）や、`aws` / `cloudflare` / `random` などの
標準 OpenTofu / Terraform Provider と同じ依存グラフで自由に組み合わせられます。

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

複数 Host と他 Provider を組み合わせた全体例は
[multi-provider composition example](/examples/multi-provider-composition/main.tf)
を参照してください。

## 次のステップ

- Provider 設定の全項目、Direct Login、Settlement、汎用
  [`takoform_resource`](/docs/resources/resource.md)、および全 18 種の Edge Forms
  `1.0.0` リソース一覧は [Provider Reference](/docs/reference.md) を参照してください。
