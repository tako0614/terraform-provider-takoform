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
    cloudflare = {
      source  = "registry.terraform.io/cloudflare/cloudflare"
      version = "~> 5.0"
    }
    random = {
      source  = "registry.terraform.io/hashicorp/random"
      version = "~> 3.7"
    }
  }
}

variable "cloud_host_endpoint" {
  type        = string
  description = "Exact origin of a managed Takoform v1 Host (for example Takoserver Cloud)."
}

variable "selfhost_endpoint" {
  type        = string
  description = "Exact origin of a self-hosted Takoform v1 Host."
}

variable "aws_region" {
  type    = string
  default = "ap-northeast-1"
}

variable "cloudflare_zone_id" {
  type = string
}

variable "runtime_input_nonce" {
  type        = string
  description = "Canonical unpadded base64url nonce (>= 16 bytes) for apply-time privateInputs."
}

variable "redis_auth_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

# Host 1: Managed Takoform v1 Host (credentials via TAKOFORM_TOKEN or token_file).
provider "takoform" {
  alias    = "cloud"
  endpoint = var.cloud_host_endpoint
}

# Host 2: Self-hosted Takoform v1 Host with independent credentials and apply-time privateInputs.
provider "takoform" {
  alias               = "selfhost"
  endpoint            = var.selfhost_endpoint
  token_file          = "/run/secrets/selfhost-takoform-token"
  runtime_input_nonce = var.runtime_input_nonce
  runtime_inputs = {
    REDIS_AUTH_TOKEN = var.redis_auth_token
  }
}

# Standard OpenTofu / Terraform peer providers keep their own credentials and state.
provider "aws" {
  region = var.aws_region
}

provider "cloudflare" {}

resource "random_id" "deployment" {
  byte_length = 4
}

# AWS owns S3 backups directly; Takoform does not wrap S3.
resource "aws_s3_bucket" "db_backups" {
  bucket = "orders-db-backups-${random_id.deployment.hex}"
}

# Generic takoform_resource manages any third-party Takoform v1 Form on Host 1.
resource "takoform_resource" "postgres" {
  provider = takoform.cloud
  form     = "https://db.forms.example/forms/PostgresDatabase/1.0.0/"
  name     = "orders-db-${random_id.deployment.hex}"

  spec_json = jsonencode({
    engine       = "postgres"
    version      = "17"
    storageGb    = 50
    backupBucket = aws_s3_bucket.db_backups.bucket
  })
}

# Generic takoform_resource on Host 2 consumes outputs from Host 1 via jsondecode().
resource "takoform_resource" "redis" {
  provider            = takoform.selfhost
  form                = "https://cache.forms.example/forms/RedisCluster/1.0.0/"
  name                = "orders-cache-${random_id.deployment.hex}"
  private_input_nonce = var.runtime_input_nonce

  spec_json = jsonencode({
    upstreamDbHost = jsondecode(takoform_resource.postgres.output_json).host
    maxMemoryMb    = 1024
  })
}

# Typed Edge Forms 1.0.0 compose in the exact same dependency graph on Host 1.
resource "takoform_module_worker" "api" {
  provider = takoform.cloud
  name     = "orders-api-${random_id.deployment.hex}"
}

resource "takoform_worker_endpoint" "api" {
  provider = takoform.cloud
  name     = "orders-api-endpoint-${random_id.deployment.hex}"

  spec = {
    worker = {
      resource_uid = takoform_module_worker.api.id
    }
  }
}

# Cloudflare DNS routes custom traffic to the WorkerEndpoint hostname.
resource "cloudflare_dns_record" "api" {
  zone_id = var.cloudflare_zone_id
  name    = "orders-api"
  type    = "CNAME"
  content = takoform_worker_endpoint.api.hostname
  ttl     = 300
}

output "api_url" {
  value = takoform_worker_endpoint.api.url
}

output "postgres_host" {
  value = jsondecode(takoform_resource.postgres.output_json).host
}

output "redis_endpoint" {
  value = jsondecode(takoform_resource.redis.output_json).endpoint
}
