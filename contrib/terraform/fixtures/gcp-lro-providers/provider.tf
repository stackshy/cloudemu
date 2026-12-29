terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "~> 6.0"
    }
    google-beta = {
      source  = "hashicorp/google-beta"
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

  certificate_manager_custom_endpoint = "${var.endpoint}/v1/"
  datastream_custom_endpoint          = "${var.endpoint}/v1/"
  privateca_custom_endpoint           = "${var.endpoint}/v1/"
  workflows_custom_endpoint           = "${var.endpoint}/v1/"
}

# API Gateway is only in the beta provider, which calls /v1beta/.
provider "google-beta" {
  project      = "cloudemu-local"
  region       = "us-central1"
  access_token = "cloudemu"

  api_gateway_custom_endpoint = "${var.endpoint}/v1beta/"
}
