# One resource of each security, management and analytics service whose stored
# values were moved to copy-on-write, so a read after every write round-trips.

locals {
  name = "cloudemu-tf-sm"
}

resource "aws_iam_role" "r" {
  name = local.name

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Action    = "sts:AssumeRole"
      Effect    = "Allow"
      Principal = { Service = "glue.amazonaws.com" }
    }]
  })

  tags = {
    env = var.tag_value
  }
}

resource "aws_kms_key" "k" {
  description = local.name

  tags = {
    env = var.tag_value
  }
}

resource "aws_secretsmanager_secret" "s" {
  name = local.name

  tags = {
    env = var.tag_value
  }
}

resource "aws_cognito_user_pool" "p" {
  name = local.name
}

resource "aws_s3_bucket" "trail" {
  bucket = local.name
}

resource "aws_cloudtrail" "t" {
  name           = local.name
  s3_bucket_name = aws_s3_bucket.trail.id
}

resource "aws_ssm_parameter" "p" {
  name  = "/cloudemu/tf/sm"
  type  = "String"
  value = "hello"

  tags = {
    env = var.tag_value
  }
}

resource "aws_glue_catalog_database" "d" {
  name = "cloudemu_tf_sm"
}

resource "aws_redshift_cluster" "c" {
  cluster_identifier  = local.name
  node_type           = "dc2.large"
  cluster_type        = "single-node"
  master_username     = "admin"
  master_password     = "Cloudemu-tf-1"
  skip_final_snapshot = true
}
