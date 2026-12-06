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
}

resource "takoform_module_worker" "example" {
  name = "cleanup-worker"
}

resource "takoform_worker_cron_trigger" "example" {
  name = "cleanup-schedule"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.example.id
    }
    cron = "*/15 * * * *"
  }
}
