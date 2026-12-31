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
  description = "Label value the lifecycle test changes to drive an in-place update"
}

provider "google" {
  project      = "cloudemu-local"
  region       = "us-central1"
  access_token = "cloudemu"

  # The provider adds v1 itself: it strips the version only from an https URL.
  service_usage_custom_endpoint    = "${var.endpoint}/"
  resource_manager_custom_endpoint = "${var.endpoint}/"
}
