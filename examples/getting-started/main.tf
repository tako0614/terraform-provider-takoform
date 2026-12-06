terraform {
  required_providers {
    random = {
      source  = "registry.terraform.io/hashicorp/random"
      version = "~> 3.7"
    }
    takoform = {
      source  = "registry.terraform.io/tako0614/takoform"
      version = "~> 5.0"
    }
  }
}

variable "takoform_endpoint" {
  type        = string
  description = "Exact origin of a compatible Takoform v1 (takoform.com/v1) Host."
}

provider "takoform" {
  endpoint = var.takoform_endpoint
  # Supply the Host bearer credential through TAKOFORM_TOKEN or TAKOFORM_TOKEN_FILE, not HCL.
}

resource "random_id" "namespace_name" {
  byte_length = 8
}

resource "takoform_edge_kv_namespace" "sessions" {
  # The peer Random provider supplies a suffix; the Takoform provider owns
  # the actual resource in the configured Host.
  name = "sessions-${random_id.namespace_name.hex}"
}

output "sessions_uid" {
  value = takoform_edge_kv_namespace.sessions.id
}
