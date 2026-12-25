resource "aws_s3_bucket" "b" {
  bucket = "cloudemu-tf-basic"

  tags = {
    env = var.tag_value
  }
}

resource "aws_dynamodb_table" "t" {
  name         = "cloudemu-tf-basic"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "id"

  tags = {
    env = var.tag_value
  }

  attribute {
    name = "id"
    type = "S"
  }
}

resource "aws_dynamodb_table" "provisioned" {
  name           = "cloudemu-tf-provisioned"
  billing_mode   = "PROVISIONED"
  read_capacity  = 5
  write_capacity = 5
  hash_key       = "id"

  attribute {
    name = "id"
    type = "S"
  }
}

resource "aws_iam_role" "r" {
  name = "cloudemu-tf-basic"

  tags = {
    env = var.tag_value
  }

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Action    = "sts:AssumeRole"
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
    }]
  })
}
