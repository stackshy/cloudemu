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
  description = "Tag value the lifecycle test changes to drive an in-place update"
}

provider "aws" {
  access_key = "test"
  secret_key = "test"
  region     = "us-east-1"

  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    ec2         = var.endpoint
    ecs         = var.endpoint
    lambda      = var.endpoint
    sqs         = var.endpoint
    sns         = var.endpoint
    eventbridge = var.endpoint
    kinesis     = var.endpoint
    sfn         = var.endpoint
    sts         = var.endpoint
  }
}
