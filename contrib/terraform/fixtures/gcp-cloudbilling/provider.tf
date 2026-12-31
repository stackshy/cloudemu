terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.0"
    }
  }
}

variable "endpoint" {
  type        = string
  description = "CloudEmu GCP endpoint URL"
}

variable "tag_value" {
  type        = string
  description = "Value the lifecycle test changes to drive an in-place update"
}

# The provider adds /v1/ itself for Cloud Billing and Resource Manager, and
# not for budgets.
provider "google" {
  project      = "cloudemu-local"
  region       = "us-central1"
  access_token = "cloudemu"

  billing_custom_endpoint          = "${var.endpoint}/v1/"
  cloud_billing_custom_endpoint    = "${var.endpoint}/"
  resource_manager_custom_endpoint = "${var.endpoint}/"
}
