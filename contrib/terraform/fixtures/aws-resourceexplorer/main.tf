resource "aws_resourceexplorer2_index" "local" {
  type = "LOCAL"
  tags = { env = var.tag_value }
}
