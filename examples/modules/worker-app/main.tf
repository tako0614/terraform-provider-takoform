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
}

resource "takoform_edge_kv_namespace" "counter" {
  name = "counter-state"
}

# The repository worker-app module assembles ModuleWorker, immutable WorkerBundle
# and WorkerVersion revisions, in-place WorkerDeployment, and WorkerEndpoint.
module "worker_app" {
  source = "../../../modules/worker-app"

  name                   = "counter"
  bundle_artifact_url    = "https://artifacts.example.com/counter/v1.tar.gz"
  bundle_artifact_sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  kv_bindings            = { COUNTER = takoform_edge_kv_namespace.counter.id }
  endpoint               = true
}

output "worker_app_url" {
  value = module.worker_app.url
}
