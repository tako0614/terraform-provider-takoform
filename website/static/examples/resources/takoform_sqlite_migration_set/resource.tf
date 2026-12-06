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

resource "takoform_sqlite_migration_set" "example" {
  name = "app-db-migrations-v1"

  spec = {
    artifact = {
      url    = "https://artifacts.example.com/migrations/v1.tar.gz"
      sha256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    }
  }
}
