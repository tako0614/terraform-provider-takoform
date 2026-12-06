terraform {
  required_version = ">= 1.8.0"

  required_providers {
    takoform = {
      source = "registry.terraform.io/tako0614/takoform"
      # Retained Provider 4 (forms.takoform.com/v1) conformance fixture.
      version = "~> 4.0"
    }
  }
}
