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

resource "takoform_container" "example" {
  name = "api-container"

  spec = {
    image             = "ghcr.io/example/api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    http_port         = 8080
    health_path       = "/healthz"
    workload_revision = "rev-1"
    environment = {
      LOG_LEVEL = "info"
    }
    outbound_internet = false
  }
}
