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

  spanner_custom_endpoint = "${var.endpoint}/v1/"
  dns_custom_endpoint     = "${var.endpoint}/dns/v1/"
  # GKE shares its path with other APIs, so the endpoint names the API. It has
  # no version: the provider's GKE client adds v1/ itself.
  container_custom_endpoint = "${var.endpoint}/container.googleapis.com/"
  # The cluster resource reads its node pools' instance groups from Compute.
  compute_custom_endpoint = "${var.endpoint}/compute/v1/"
}
