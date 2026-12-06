terraform {
  required_providers {
    takoform = {
      source  = "registry.terraform.io/tako0614/takoform"
      version = "~> 5.0"
    }
    aws = {
      source  = "registry.terraform.io/hashicorp/aws"
      version = "~> 6.0"
    }
  }
}

provider "takoform" {
  endpoint = var.takoform_endpoint
  # Supply credentials via TAKOFORM_TOKEN or TAKOFORM_TOKEN_FILE.
}

provider "aws" {
  region = var.aws_region
}

variable "takoform_endpoint" {
  type = string
}

variable "aws_region" {
  type    = string
  default = "ap-northeast-1"
}

variable "artifact_bucket_name" {
  type = string
}

# Industry-standard/provider-native infrastructure remains owned by its own
# provider. Takoform does not wrap S3 as a Form or proxy AWS credentials.
resource "aws_s3_bucket" "artifacts" {
  bucket = var.artifact_bucket_name
}

# tako0614 Edge Forms 1.0.0 participate in the same OpenTofu/Terraform dependency graph.
resource "takoform_edge_kv_namespace" "sessions" {
  name = "sessions"

  depends_on = [aws_s3_bucket.artifacts]
}
