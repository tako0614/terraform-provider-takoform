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

resource "takoform_resource" "example" {
  form = "https://db.forms.example/forms/PostgresDatabase/1.0.0/"
  name = "orders-db"

  spec_json = jsonencode({
    engine    = "postgres"
    version   = "17"
    storageGb = 20
  })
}

output "database_connection" {
  value = jsondecode(takoform_resource.example.output_json)
}
