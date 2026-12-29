resource "aws_resourceexplorer2_index" "local" {
  type = "LOCAL"
  tags = { env = var.tag_value }
}

# A view needs the region's index first.
resource "aws_resourceexplorer2_view" "default" {
  name         = "cloudemu-tf-view"
  default_view = true
  tags         = { env = var.tag_value }

  filters {
    filter_string = "service:s3"
  }

  included_property {
    name = "tags"
  }

  depends_on = [aws_resourceexplorer2_index.local]
}
