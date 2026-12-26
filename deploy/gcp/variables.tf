variable "project_id" {
  description = "GCP project hosting the service, database and BigQuery jobs."
  type        = string
}
variable "region" {
  type    = string
  default = "europe-west1"
}
variable "name" {
  type    = string
  default = "finops-ttl"
  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{4,24}[a-z0-9]$", var.name))
    error_message = "Use 6 to 26 lowercase characters for the resource prefix."
  }
}

variable "image" {
  type        = string
  description = "Full container image URL. Leave blank on the initial identity and registry bootstrap."
  default     = ""
}

variable "database_password" {
  description = "Dedicated Cloud SQL password, provided via TF_VAR_database_password. Use 32 or more URL-safe random characters."
  type        = string
  ephemeral   = true
  sensitive   = true
  validation {
    condition     = can(regex("^[A-Za-z0-9_-]{32,128}$", var.database_password))
    error_message = "Provide 32 to 128 URL-safe characters."
  }
}

variable "viewers" {
  type        = set(string)
  description = "Named IAM users or groups who can invoke the dashboard."
  default     = []
  validation {
    condition     = alltrue([for v in var.viewers : can(regex("^(user|group):[^@ ]+@[^@ ]+$", v))])
    error_message = "Only named user: or group: principals are allowed."
  }
}

variable "gcp_exports" {
  type        = map(string)
  description = "Map of source project ID to project.dataset.table or authorized view."
  default     = {}
  validation {
    condition     = alltrue([for table in values(var.gcp_exports) : can(regex("^[a-z0-9-]+[.][a-zA-Z0-9_]+[.][a-zA-Z0-9_-]+$", table))])
    error_message = "Supply fully qualified BigQuery table names."
  }
}

variable "aws_roles" {
  type        = set(string)
  default     = []
  description = "Role ARNs from the target account modules."
  validation {
    condition     = alltrue([for arn in var.aws_roles : can(regex("^arn:aws:iam::[0-9]{12}:role/[A-Za-z0-9_+=,.@/-]+$", arn))])
    error_message = "Use an IAM role ARN in the standard AWS partition."
  }
}

variable "azure_subscriptions" {
  type        = map(object({ tenant_id = string, client_id = string }))
  description = "Subscription ID to Entra application mapping."
  default     = {}
}

variable "tag_keys" {
  type    = object({ owner = string, project = string, ttl = string })
  default = { owner = "owner", project = "project", ttl = "ttl" }
  validation {
    condition     = length(distinct([for k in values(var.tag_keys) : lower(trimspace(k))])) == 3 && alltrue([for k in values(var.tag_keys) : trimspace(k) != ""])
    error_message = "Tag keys must be non-empty and different."
  }
}

variable "cloud_tag_keys" {
  description = "Optional per-provider overrides, for example aws = { owner = \"Owner\", project = \"Project\", ttl = \"TTL\" }."
  type        = map(object({ owner = string, project = string, ttl = string }))
  default     = {}
  validation {
    condition     = alltrue([for cloud, keys in var.cloud_tag_keys : contains(["gcp", "azure", "aws"], cloud) && length(distinct([for k in values(keys) : lower(trimspace(k))])) == 3 && alltrue([for k in values(keys) : trimspace(k) != ""])])
    error_message = "Supply three distinct non-empty keys for gcp, azure or aws."
  }
}

variable "master_key_secret" {
  description = "Optional existing Secret Manager secret for encrypted notification channels. Only pass the ID and the pinned version."
  type        = object({ id = string, version = number })
  default     = null
}

variable "slack" {
  description = "Optional Slack bot: daily report and answers in one channel. The tokens stay in existing Secret Manager secrets."
  type = object({
    channel          = string
    report_schedule  = optional(string, "0 8 * * *")
    bot_token_secret = object({ id = string, version = number })
    app_token_secret = object({ id = string, version = number })
  })
  default = null
  validation {
    condition     = var.slack == null || can(regex("^[CG][A-Z0-9]{6,}$", var.slack.channel))
    error_message = "Use the channel ID, such as C0123456789, not its name."
  }
}
