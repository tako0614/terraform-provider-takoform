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
  name = "jobs-worker"
}

resource "takoform_at_least_once_queue" "example" {
  name = "jobs-queue"

  spec = {
    delivery_delay_seconds    = 0
    message_retention_seconds = 345600
  }
}

resource "takoform_queue_consumer" "example" {
  name = "jobs-consumer"

  spec = {
    queue = {
      resource_uid = takoform_at_least_once_queue.example.id
    }
    worker = {
      resource_uid = takoform_module_worker.example.id
    }
    max_batch_size            = 10
    max_batch_timeout_seconds = 5
    max_concurrency           = 1
    max_retries               = 3
    retry_delay_seconds       = 60
  }
}
