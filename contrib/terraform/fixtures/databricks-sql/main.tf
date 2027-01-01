resource "databricks_sql_endpoint" "warehouse" {
  name             = "cloudemu-tf-warehouse"
  cluster_size     = "2X-Small"
  max_num_clusters = 1
  auto_stop_mins   = 20

  tags {
    custom_tags {
      key   = "env"
      value = var.tag_value
    }
  }
}
