data "databricks_current_metastore" "regional" {}

# The workspace id of the listener's own host, the default workspace.
resource "databricks_metastore_assignment" "default" {
  workspace_id = 4482974862900853
  metastore_id = data.databricks_current_metastore.regional.id
}

resource "databricks_catalog" "sales" {
  name       = "cloudemu_tf"
  comment    = "env ${var.tag_value}"
  properties = { env = var.tag_value }

  depends_on = [databricks_metastore_assignment.default]
}

resource "databricks_schema" "orders" {
  catalog_name = databricks_catalog.sales.name
  name         = "orders"
  comment      = "env ${var.tag_value}"
  properties   = { env = var.tag_value }
}

resource "databricks_volume" "raw" {
  catalog_name = databricks_catalog.sales.name
  schema_name  = databricks_schema.orders.name
  name         = "raw"
  volume_type  = "MANAGED"
  comment      = "env ${var.tag_value}"
}

resource "databricks_storage_credential" "lake" {
  name    = "cloudemu-tf-lake"
  comment = "env ${var.tag_value}"

  azure_managed_identity {
    access_connector_id = "/subscriptions/${var.subscription_id}/resourceGroups/cloudemu-tf/providers/Microsoft.Databricks/accessConnectors/lake"
  }

  depends_on = [databricks_metastore_assignment.default]
}

resource "databricks_external_location" "landing" {
  name            = "cloudemu-tf-landing"
  url             = "abfss://landing@cloudemutf.dfs.core.windows.net/in"
  credential_name = databricks_storage_credential.lake.name
  comment         = "env ${var.tag_value}"
}
