# A plan after the restore steps shows a change if the layer is lost.
resource "aws_lambda_layer_version" "deps" {
  layer_name          = "cloudemu-tf-layer"
  filename            = "layer.zip"
  source_code_hash    = filebase64sha256("layer.zip")
  compatible_runtimes = ["python3.12"]

  lifecycle {
    postcondition {
      condition     = self.code_sha256 == filebase64sha256("layer.zip")
      error_message = "CodeSha256 of the layer is not the hash of its zip."
    }
  }
}

resource "aws_lambda_function" "app" {
  function_name    = "cloudemu-tf-layer-fn"
  role             = "arn:aws:iam::123456789012:role/lambda"
  runtime          = "python3.12"
  handler          = "index.handler"
  filename         = "function.zip"
  source_code_hash = filebase64sha256("function.zip")
  layers           = [aws_lambda_layer_version.deps.arn]

  tags = {
    env = var.tag_value
  }

  lifecycle {
    postcondition {
      condition     = self.code_sha256 == filebase64sha256("function.zip")
      error_message = "CodeSha256 of the function is not the hash of its own zip."
    }
  }
}
