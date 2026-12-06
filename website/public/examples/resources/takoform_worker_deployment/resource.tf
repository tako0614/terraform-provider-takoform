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

resource "takoform_worker_bundle" "example" {
  name = "api-bundle-v1"

  spec = {
    artifact = {
      url    = "https://artifacts.example.com/worker/v1.tar.gz"
      sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    }
  }
}

resource "takoform_worker_version" "example" {
  name = "api-version-v1"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.example.id
    }
    bundle = {
      resource_uid = takoform_worker_bundle.example.id
    }
    handlers = ["fetch"]
  }
}

resource "takoform_worker_deployment" "example" {
  name = "api-deployment"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.example.id
    }
    versions = [
      {
        worker_version = {
          resource_uid = takoform_worker_version.example.id
        }
        weight = 10000
      },
    ]
  }
}
