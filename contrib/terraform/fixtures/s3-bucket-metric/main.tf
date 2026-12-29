resource "aws_s3_bucket" "metrics" {
  bucket = "cloudemu-tf-bucket-metric"
}

resource "aws_s3_bucket_metric" "all" {
  bucket = aws_s3_bucket.metrics.id
  name   = "EntireBucket"
}

resource "aws_s3_bucket_metric" "filtered" {
  bucket = aws_s3_bucket.metrics.id
  name   = "docs"

  filter {
    prefix = "docs/${var.tag_value}/"

    tags = {
      class = var.tag_value
      env   = "prod"
    }
  }
}

resource "aws_s3_bucket_metric" "one_tag" {
  bucket = aws_s3_bucket.metrics.id
  name   = "one-tag"

  filter {
    tags = {
      class = var.tag_value
    }
  }
}
