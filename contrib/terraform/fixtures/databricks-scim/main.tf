resource "databricks_user" "ada" {
  user_name    = "ada@example.com"
  display_name = "Ada ${var.tag_value}"
}

resource "databricks_service_principal" "ci" {
  display_name         = "ci ${var.tag_value}"
  allow_cluster_create = true
}

resource "databricks_group" "engineers" {
  display_name               = "engineers ${var.tag_value}"
  allow_instance_pool_create = true
}

resource "databricks_group_member" "ada" {
  group_id  = databricks_group.engineers.id
  member_id = databricks_user.ada.id
}

resource "databricks_group_member" "ci" {
  group_id  = databricks_group.engineers.id
  member_id = databricks_service_principal.ci.id
}
