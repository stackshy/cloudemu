resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-table"
  location = "eastus"
}

resource "azurerm_storage_account" "sa" {
  name                     = "cloudemutftable"
  resource_group_name      = azurerm_resource_group.rg.name
  location                 = azurerm_resource_group.rg.location
  account_tier             = "Standard"
  account_replication_type = "LRS"
}

# By account name, not id: azurerm then uses the table service itself, and the
# entity needs the table's URL as its id.
resource "azurerm_storage_table" "table" {
  name                 = "people"
  storage_account_name = azurerm_storage_account.sa.name
}

resource "azurerm_storage_table_entity" "alice" {
  storage_table_id = azurerm_storage_table.table.id
  partition_key    = "org"
  row_key          = "alice"
  entity           = { env = var.tag_value }
}
