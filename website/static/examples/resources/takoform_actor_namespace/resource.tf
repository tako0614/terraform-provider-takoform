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
  name = "counter-worker"
}

resource "takoform_actor_namespace" "example" {
  name = "counter-actor"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.example.id
    }
    class_name = "CounterActor"
  }
}
