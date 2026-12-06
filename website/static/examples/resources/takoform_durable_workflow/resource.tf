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
  name = "orders-worker"
}

resource "takoform_durable_workflow" "example" {
  name = "order-workflow"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.example.id
    }
    class_name = "OrderWorkflow"
  }
}
