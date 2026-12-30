resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-databricks"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_databricks_workspace" "ws" {
  name                = "cloudemu-tf-dbx"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  sku                 = "premium"
  tags                = { env = var.tag_value }
}

data "databricks_current_user" "me" {
  depends_on = [azurerm_databricks_workspace.ws]
}

resource "databricks_cluster" "cluster" {
  cluster_name            = "cloudemu-tf-cluster"
  num_workers             = 1
  spark_version           = "15.4.x-scala2.12"
  node_type_id            = "Standard_DS3_v2"
  autotermination_minutes = 20
  custom_tags             = { env = var.tag_value }

  depends_on = [azurerm_databricks_workspace.ws]
}

resource "databricks_job" "job" {
  name = "cloudemu-tf-job"
  tags = { env = var.tag_value }

  task {
    task_key = "main"

    new_cluster {
      num_workers   = 1
      spark_version = "15.4.x-scala2.12"
      node_type_id  = "Standard_DS3_v2"
    }

    notebook_task {
      notebook_path = "/Shared/cloudemu"
    }
  }

  depends_on = [azurerm_databricks_workspace.ws]
}

output "user_name" {
  value = data.databricks_current_user.me.user_name
}
