# One resource of each compute and messaging service whose stored values were
# moved to copy-on-write, so a read after every write round-trips.

locals {
  name = "cloudemu-tf-cm"
  role = "arn:aws:iam::000000000000:role/cloudemu-tf-cm"
}

resource "aws_instance" "i" {
  ami           = "ami-12345678"
  instance_type = "m5.large"

  tags = {
    env = var.tag_value
  }
}

resource "aws_ecs_cluster" "c" {
  name = local.name
}

resource "aws_lambda_function" "f" {
  function_name    = local.name
  role             = local.role
  handler          = "index.handler"
  runtime          = "python3.12"
  filename         = "${path.module}/function.zip"
  source_code_hash = filebase64sha256("${path.module}/function.zip")
}

resource "aws_sqs_queue" "q" {
  name = local.name

  tags = {
    env = var.tag_value
  }
}

resource "aws_sns_topic" "t" {
  name = local.name

  tags = {
    env = var.tag_value
  }
}

resource "aws_cloudwatch_event_rule" "r" {
  name = local.name

  event_pattern = jsonencode({
    source = ["cloudemu.test"]
  })
}

resource "aws_kinesis_stream" "k" {
  name        = local.name
  shard_count = 1
}

resource "aws_sfn_state_machine" "s" {
  name     = local.name
  role_arn = local.role

  definition = jsonencode({
    StartAt = "Pass"
    States = {
      Pass = {
        Type = "Pass"
        End  = true
      }
    }
  })
}
