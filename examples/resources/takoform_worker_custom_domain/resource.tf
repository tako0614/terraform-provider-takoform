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
  name = "api-worker"
}

resource "takoform_worker_custom_domain" "example" {
  name = "api-custom-domain"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.example.id
    }
    hostname = "api.example.com"
  }
}

output "worker_custom_domain_hostname" {
  value = takoform_worker_custom_domain.example.hostname
}

output "worker_custom_domain_url" {
  value = takoform_worker_custom_domain.example.url
}
