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

# Any access token works.
provider "google" {
  project      = "cloudemu-local"
  region       = "us-central1"
  access_token = "cloudemu"

  pubsub_custom_endpoint = "${var.endpoint}/v1/"
}
