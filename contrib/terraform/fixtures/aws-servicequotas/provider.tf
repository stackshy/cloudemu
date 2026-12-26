terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }
}

variable "endpoint" {
  type        = string
  description = "CloudEmu AWS endpoint URL"
}

variable "tag_value" {
  type        = string
  description = "Set by the lifecycle test; the row runs no update step, so nothing reads it"
}

provider "aws" {
  access_key = "test"
  secret_key = "test"
  region     = "us-east-1"

  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    servicequotas = var.endpoint
    sts           = var.endpoint
  }
}
