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

resource "takoform_at_least_once_queue" "example" {
  name = "jobs-queue"

  spec = {
    delivery_delay_seconds    = 0
    message_retention_seconds = 345600
  }
}
