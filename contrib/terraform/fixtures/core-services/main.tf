resource "aws_sns_topic" "t" {
  name = "cloudemu-tf-core"

  tags = {
    env = var.tag_value
  }
}

resource "aws_secretsmanager_secret" "s" {
  name = "cloudemu-tf-core"

  tags = {
    env = var.tag_value
  }
}

resource "aws_kms_key" "k" {
  description = "cloudemu-tf-core"

  tags = {
    env = var.tag_value
  }
}

resource "aws_ssm_parameter" "p" {
  name  = "/cloudemu/tf/core"
  type  = "String"
  value = "hello"

  tags = {
    env = var.tag_value
  }
}
