# Inventory is independent of billing. No inventory readers are created by default.
variable "inventory" {
  description = "Optional subset of billing sources to scan. AWS keys are 12-digit account IDs."
  type = object({
    gcp_projects        = optional(set(string), [])
    azure_subscriptions = optional(set(string), [])
    aws_regions         = optional(map(set(string)), {})
    unused_ips          = optional(bool, false)
    catalog_clouds      = optional(set(string), [])
  })
  default = {}
  validation {
    condition = (
      alltrue([for project in var.inventory.gcp_projects : contains(keys(var.gcp_exports), project)]) &&
      alltrue([for subscription in var.inventory.azure_subscriptions : contains(keys(var.azure_subscriptions), subscription)]) &&
      alltrue([for id in keys(var.inventory.aws_regions) : contains([for arn in var.aws_roles : split(":", arn)[4]], id)])
    )
    error_message = "Inventory must be a subset of the configured billing projects, accounts and subscriptions."
  }
  validation {
    condition = alltrue([for id, regions in var.inventory.aws_regions :
      can(regex("^[0-9]{12}$", id)) && length(regions) > 0 &&
      alltrue([for region in regions : can(regex("^[a-z]{2}(-[a-z]+)+-[0-9]+$", region))])
    ])
    error_message = "Each AWS inventory account needs one or more explicit regions."
  }
  validation {
    condition = alltrue([for c in var.inventory.catalog_clouds :
      (c == "aws" && length(var.inventory.aws_regions) > 0) || (c == "azure" && length(var.inventory.azure_subscriptions) > 0)
    ])
    error_message = "Automatic public price requests in this module support aws and azure. Supply explicit rates for other classes."
  }
}

variable "inventory_rates" {
  description = "Approved USD SKU rates. Keep empty when using public price lookup."
  type = list(object({
    cloud         = string
    location      = string
    kind          = string
    class         = string
    hourlyUSD     = number
    perGiBHourUSD = optional(number, 0)
    discountPct   = optional(number, 0)
    source        = string
  }))
  default = []
  validation {
    condition     = length(var.inventory_rates) == 0 || (local.inventory_enabled && length(var.inventory.catalog_clouds) == 0)
    error_message = "Approved rates require inventory and cannot be combined with public price lookup."
  }
  validation {
    condition = alltrue([for r in var.inventory_rates :
      contains(["gcp", "aws", "azure"], r.cloud) && trimspace(r.location) != "" && trimspace(r.kind) != "" && trimspace(r.class) != "" && r.hourlyUSD >= 0 && r.perGiBHourUSD >= 0 &&
      r.discountPct >= 0 && r.discountPct <= 100 && trimspace(r.source) != ""
    ])
    error_message = "Supply nonnegative rates, a source and a discount from 0 to 100."
  }
  validation {
    condition     = length(distinct([for r in var.inventory_rates : jsonencode([r.cloud, r.location, r.kind, r.class])])) == length(var.inventory_rates)
    error_message = "Only one rate can apply per cloud, location, resource kind and class."
  }
}

variable "max_scan_gb" {
  description = "Optional maximum GiB per GCP billing query. Zero keeps the existing unlimited setting."
  type        = number
  default     = 0
  validation {
    condition     = var.max_scan_gb >= 0 && floor(var.max_scan_gb) == var.max_scan_gb && var.max_scan_gb <= 2147483647
    error_message = "max_scan_gb must be a non-negative integer up to 2147483647."
  }
}

locals {
  inventory_accounts = {
    gcp   = var.inventory.gcp_projects
    azure = var.inventory.azure_subscriptions
    aws   = toset(keys(var.inventory.aws_regions))
  }
  inventory_enabled = anytrue([for ids in local.inventory_accounts : length(ids) > 0])
  inventory_params = { for cloud, accounts in local.inventory_accounts : cloud => {
    for account in accounts : account => {
      inventory         = "true"
      inventory_ips     = tostring(cloud != "aws" && var.inventory.unused_ips)
      inventory_catalog = tostring(contains(var.inventory.catalog_clouds, cloud))
    }
  } }
}

resource "google_project_iam_custom_role" "inventory" {
  for_each = var.inventory.gcp_projects
  project  = each.key
  role_id  = "finopsInventory_${replace(var.name, "-", "_")}"
  title    = "FinOps inventory reader (${var.name})"
  permissions = concat([
    "resourcemanager.projects.get",
    "compute.instances.list",
    "compute.disks.list"
  ], var.inventory.unused_ips ? ["compute.addresses.list"] : [])
  depends_on = [google_project_service.api]
}

resource "google_project_iam_member" "inventory" {
  for_each = google_project_iam_custom_role.inventory
  project  = each.key
  role     = each.value.name
  member   = local.member
}
