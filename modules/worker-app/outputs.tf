output "worker_id" {
  value       = takoform_module_worker.this.id
  description = "Immutable Host-issued Resource UID of the ModuleWorker."
}

output "worker_name" {
  value       = takoform_module_worker.this.name
  description = "Portable name of the ModuleWorker identity."
}

output "worker_phase" {
  value       = takoform_module_worker.this.phase
  description = "Current Host lifecycle phase of the ModuleWorker."
}

output "bundle_id" {
  value       = takoform_worker_bundle.this.id
  description = "Immutable Host-issued Resource UID of the current WorkerBundle."
}

output "bundle_name" {
  value       = takoform_worker_bundle.this.name
  description = "Name of the current WorkerBundle revision."
}

output "version_id" {
  value       = takoform_worker_version.this.id
  description = "Immutable Host-issued Resource UID of the current WorkerVersion."
}

output "version_name" {
  value       = takoform_worker_version.this.name
  description = "Name of the current WorkerVersion revision."
}

output "deployment_id" {
  value       = takoform_worker_deployment.this.id
  description = "Immutable Host-issued Resource UID of the WorkerDeployment."
}

output "deployment_name" {
  value       = takoform_worker_deployment.this.name
  description = "Name of the WorkerDeployment routing traffic to this worker."
}

output "hostname" {
  value       = var.endpoint ? takoform_worker_endpoint.this[0].hostname : null
  description = "Canonical hostname assigned by the Host when endpoint = true."
}

output "url" {
  value       = var.endpoint ? takoform_worker_endpoint.this[0].url : null
  description = "Canonical HTTPS address assigned by the Host when endpoint = true."
}
