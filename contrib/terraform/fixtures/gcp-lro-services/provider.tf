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

  alloydb_custom_endpoint           = "${var.endpoint}/v1/"
  artifact_registry_custom_endpoint = "${var.endpoint}/v1/"
  cloud_run_v2_custom_endpoint      = "${var.endpoint}/v2/"
  cloudfunctions2_custom_endpoint   = "${var.endpoint}/v2/"
  eventarc_custom_endpoint          = "${var.endpoint}/v1/"
  redis_custom_endpoint             = "${var.endpoint}/v1/"
}
