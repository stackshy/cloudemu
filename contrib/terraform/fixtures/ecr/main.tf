# An ECR repository a CI pipeline pushes to with docker: the repository, its
# scan-on-push and tag-mutability settings, and the registry credential
# (GetAuthorizationToken) `docker login` uses against the registry v2 API.

resource "aws_ecr_repository" "app" {
  name                 = "cloudemu-tf/app"
  image_tag_mutability = "IMMUTABLE"
  force_delete         = true

  image_scanning_configuration {
    scan_on_push = true
  }

  tags = {
    team = "platform"
    env  = var.tag_value
  }
}

data "aws_ecr_authorization_token" "token" {
  registry_id = aws_ecr_repository.app.registry_id
}

output "repository_url" {
  value = aws_ecr_repository.app.repository_url
}

output "proxy_endpoint" {
  value = data.aws_ecr_authorization_token.token.proxy_endpoint
}
