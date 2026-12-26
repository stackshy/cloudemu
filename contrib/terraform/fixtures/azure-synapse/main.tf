resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-synapse"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_storage_account" "lake" {
  name                     = "cloudemutfsynlake"
  resource_group_name      = azurerm_resource_group.rg.name
  location                 = azurerm_resource_group.rg.location
  account_tier             = "Standard"
  account_replication_type = "LRS"
  account_kind             = "StorageV2"
  is_hns_enabled           = true
}

# The filesystem ID is a literal: an azurerm_storage_data_lake_gen2_filesystem
# needs the storage data plane, which the provider cannot reach here.
# The update step changes the tags and flips the settings.
resource "azurerm_synapse_workspace" "ws" {
  name                                 = "cloudemu-tf-synapse"
  resource_group_name                  = azurerm_resource_group.rg.name
  location                             = azurerm_resource_group.rg.location
  storage_data_lake_gen2_filesystem_id = "https://${azurerm_storage_account.lake.name}.dfs.core.windows.net/synapse"
  sql_administrator_login              = "sqladminuser"
  sql_administrator_login_password     = "H@Sh1CoR3!"
  sql_identity_control_enabled         = var.tag_value == "v1"
  tags                                 = { env = var.tag_value }

  identity {
    type = "SystemAssigned"
  }
}

resource "azurerm_synapse_sql_pool" "pool" {
  name                      = "cloudemutfpool"
  synapse_workspace_id      = azurerm_synapse_workspace.ws.id
  sku_name                  = "DW100c"
  create_mode               = "Default"
  storage_account_type      = "GRS"
  data_encrypted            = var.tag_value != "v1"
  geo_backup_policy_enabled = var.tag_value == "v1"
  tags                      = { env = var.tag_value }
}
