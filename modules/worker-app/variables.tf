variable "name" {
  type        = string
  description = "Portable Takoform Resource name for the ModuleWorker identity (1..109 ASCII letters, digits, '.', '_', or '-', starting with an ASCII letter or digit so derived child names stay within the 128-character limit)."

  validation {
    condition     = can(regex("^[A-Za-z0-9][A-Za-z0-9._-]{0,108}$", var.name))
    error_message = "name must be 1..109 ASCII letters, digits, '.', '_', or '-', starting with an ASCII letter or digit."
  }
}

variable "bundle_artifact_url" {
  type        = string
  description = "Public HTTPS URL of the immutable ES module bundle archive without credentials, query parameters, or fragment."
}

variable "bundle_artifact_sha256" {
  type        = string
  description = "Expected SHA-256 digest of the bundle archive as 64 lowercase hexadecimal characters."

  validation {
    condition     = can(regex("^[0-9a-f]{64}$", var.bundle_artifact_sha256))
    error_message = "bundle_artifact_sha256 must be 64 lowercase hexadecimal characters."
  }
}

variable "bundle_name" {
  type        = string
  default     = null
  description = "Optional explicit Resource name for the immutable WorkerBundle. Defaults to <name>-b-<12-char sha256 prefix> so new builds roll forward cleanly."
}

variable "version_name" {
  type        = string
  default     = null
  description = "Optional explicit Resource name for the immutable WorkerVersion. Defaults to <name>-v-<12-char spec fingerprint> so new versions roll forward cleanly."
}

variable "handlers" {
  type        = set(string)
  default     = ["fetch"]
  description = "Worker event handlers activated by this version (subset of fetch, scheduled, queue)."
}

variable "vars" {
  type        = any
  default     = {}
  description = "Non-secret JSON configuration encoded into spec.vars_json. Each value keeps its JSON type. Never place secrets here."

  validation {
    condition     = startswith(jsonencode(var.vars), "{")
    error_message = "vars must be an object of names to JSON values, for example { enabled = true, retries = 3, label = \"prod\" }."
  }
}

variable "required_sensitive_vars" {
  type        = set(string)
  default     = []
  description = "Names of secret variables supplied at apply time via provider runtime_inputs (uppercase ASCII identifiers). Values never enter state."
}

variable "private_input_nonce" {
  type        = string
  default     = null
  description = "Optional execution-owner nonce matching provider runtime_input_nonce to trigger private-input delivery or WorkerVersion replacement on secret rotation."
}

variable "kv_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to EdgeKVNamespace Resource UID (id)."
}

variable "bucket_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to ObjectBucket Resource UID (id)."
}

variable "sqlite_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to SQLiteDatabase Resource UID (id)."
}

variable "queue_producer_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to AtLeastOnceQueue Resource UID (id)."
}

variable "service_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to target ModuleWorker Resource UID (id)."
}

variable "actor_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to ActorNamespace Resource UID (id)."
}

variable "workflow_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to DurableWorkflow Resource UID (id)."
}

variable "container_bindings" {
  type        = map(string)
  default     = {}
  description = "Map of Worker runtime binding name to Container Resource UID (id)."
}

variable "assets" {
  type = object({
    bundle_uid         = string
    run_worker_first   = optional(bool, false)
    not_found_handling = optional(string, "none")
  })
  default     = null
  description = "Optional static asset routing attaching a StaticAssetBundle Resource UID to this WorkerVersion."
}

variable "endpoint" {
  type        = bool
  default     = false
  description = "When true, creates a takoform_worker_endpoint exposing the Worker on a Host-assigned HTTPS origin."
}

variable "offering_id" {
  type        = string
  default     = null
  description = "Optional Settlement Offering ID for the ModuleWorker resource."
}

variable "offering_revision" {
  type        = string
  default     = null
  description = "Optional Settlement Offering revision for the ModuleWorker resource (requires offering_id)."
}

variable "allowance_id" {
  type        = string
  default     = null
  description = "Optional Settlement Allowance ID for a paid ModuleWorker Offering. Omit for free Offerings."
}
