terraform {
  required_providers {
    databricks = {
      source  = "databricks/databricks"
      version = "~> 1.0"
    }
  }
}

variable "metadata_host" {
  type        = string
  description = "CloudEmu Azure listener as host:port"
}

variable "subscription_id" {
  type        = string
  description = "Subscription the CloudEmu Azure listener serves"
}

variable "tag_value" {
  type        = string
  description = "Value the lifecycle test changes to drive an in-place update"
}

# The listener's own host names no workspace, so this is the default workspace.
provider "databricks" {
  host      = "https://${var.metadata_host}"
  token     = "cloudemu"
  auth_type = "pat"
}
