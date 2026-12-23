terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = ">= 6.0" # tested with 6.75
    }
  }
}

# No endpoints block. Locally, AWS_ENDPOINT_URL points the provider at cloudemu.
# In production leave it unset and use real credentials.
provider "aws" {
  region = "us-east-1"

  # Only needed locally, where there is no real STS/IMDS. Remove for production.
  skip_credentials_validation = true
  skip_requesting_account_id  = true
  skip_metadata_api_check     = true
}

resource "aws_s3_bucket" "data" {
  bucket = "local-dev-tf-bucket"
}

resource "aws_sqs_queue" "jobs" {
  name = "local-dev-tf-queue"
}

output "bucket" {
  value = aws_s3_bucket.data.bucket
}

output "queue_url" {
  value = aws_sqs_queue.jobs.url
}
