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

# Every service the fixture uses has its own custom endpoint; a missing one
# would call the real API. Any access token works.
provider "google" {
  project      = "cloudemu-local"
  region       = "us-central1"
  access_token = "cloudemu"

  resource_manager_custom_endpoint = "${var.endpoint}/"
  cloud_billing_custom_endpoint    = "${var.endpoint}/"
  service_usage_custom_endpoint    = "${var.endpoint}/v1/"
  compute_custom_endpoint          = "${var.endpoint}/compute/v1/"
  pubsub_custom_endpoint           = "${var.endpoint}/v1/"
}

# The project resource adds /v1/ to the endpoint and the lien resource does not:
# the provider strips the version of an https endpoint only.
provider "google" {
  alias = "liens"

  project      = "cloudemu-local"
  region       = "us-central1"
  access_token = "cloudemu"

  resource_manager_custom_endpoint = "${var.endpoint}/v1/"
}
