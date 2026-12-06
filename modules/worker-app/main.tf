# The repository `worker-app` module for Provider 5 (Takoform v1 / takoform.com/v1):
# assembles one ES Module Worker across ModuleWorker, immutable WorkerBundle and
# WorkerVersion revisions, in-place WorkerDeployment, and optional WorkerEndpoint.

locals {
  vars_json = jsonencode(var.vars)

  kv_bindings = [
    for binding_name in sort(keys(var.kv_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.kv_bindings[binding_name] }
    }
  ]

  bucket_bindings = [
    for binding_name in sort(keys(var.bucket_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.bucket_bindings[binding_name] }
    }
  ]

  sqlite_bindings = [
    for binding_name in sort(keys(var.sqlite_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.sqlite_bindings[binding_name] }
    }
  ]

  queue_producer_bindings = [
    for binding_name in sort(keys(var.queue_producer_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.queue_producer_bindings[binding_name] }
    }
  ]

  service_bindings = [
    for binding_name in sort(keys(var.service_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.service_bindings[binding_name] }
    }
  ]

  actor_bindings = [
    for binding_name in sort(keys(var.actor_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.actor_bindings[binding_name] }
    }
  ]

  workflow_bindings = [
    for binding_name in sort(keys(var.workflow_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.workflow_bindings[binding_name] }
    }
  ]

  container_bindings = [
    for binding_name in sort(keys(var.container_bindings)) : {
      name     = binding_name
      resource = { resource_uid = var.container_bindings[binding_name] }
    }
  ]

  assets = var.assets == null ? null : {
    bundle             = { resource_uid = var.assets.bundle_uid }
    run_worker_first   = var.assets.run_worker_first
    not_found_handling = var.assets.not_found_handling
  }

  derived_bundle_name = "${var.name}-b-${substr(var.bundle_artifact_sha256, 0, 12)}"
  derived_version_name = "${var.name}-v-${substr(sha256(jsonencode({
    bundle_artifact_url     = var.bundle_artifact_url
    bundle_artifact_sha256  = var.bundle_artifact_sha256
    handlers                = sort(tolist(var.handlers))
    vars_json               = local.vars_json
    required_sensitive_vars = sort(tolist(var.required_sensitive_vars))
    private_input_nonce     = var.private_input_nonce
    kv_bindings             = local.kv_bindings
    bucket_bindings         = local.bucket_bindings
    sqlite_bindings         = local.sqlite_bindings
    queue_producer_bindings = local.queue_producer_bindings
    service_bindings        = local.service_bindings
    actor_bindings          = local.actor_bindings
    workflow_bindings       = local.workflow_bindings
    container_bindings      = local.container_bindings
    assets                  = local.assets
  })), 0, 12)}"
}

resource "takoform_module_worker" "this" {
  name              = var.name
  offering_id       = var.offering_id
  offering_revision = var.offering_revision
  allowance_id      = var.allowance_id
}

resource "takoform_worker_bundle" "this" {
  name = coalesce(var.bundle_name, local.derived_bundle_name)

  spec = {
    artifact = {
      url    = var.bundle_artifact_url
      sha256 = var.bundle_artifact_sha256
    }
  }

  lifecycle {
    create_before_destroy = true
  }
}

resource "takoform_worker_version" "this" {
  name                = coalesce(var.version_name, local.derived_version_name)
  private_input_nonce = var.private_input_nonce

  spec = {
    worker                  = { resource_uid = takoform_module_worker.this.id }
    bundle                  = { resource_uid = takoform_worker_bundle.this.id }
    handlers                = var.handlers
    vars_json               = local.vars_json
    required_sensitive_vars = var.required_sensitive_vars
    kv_bindings             = local.kv_bindings
    bucket_bindings         = local.bucket_bindings
    sqlite_bindings         = local.sqlite_bindings
    queue_producer_bindings = local.queue_producer_bindings
    service_bindings        = local.service_bindings
    actor_bindings          = local.actor_bindings
    workflow_bindings       = local.workflow_bindings
    container_bindings      = local.container_bindings
    assets                  = local.assets
  }

  lifecycle {
    create_before_destroy = true
  }
}

resource "takoform_worker_deployment" "this" {
  name = "${var.name}-deployment"

  spec = {
    worker = { resource_uid = takoform_module_worker.this.id }
    versions = [
      {
        worker_version = { resource_uid = takoform_worker_version.this.id }
        weight         = 10000
      },
    ]
  }
}

resource "takoform_worker_endpoint" "this" {
  count = var.endpoint ? 1 : 0

  name = "${var.name}-endpoint"

  spec = {
    worker = { resource_uid = takoform_module_worker.this.id }
  }

  depends_on = [takoform_worker_deployment.this]
}
