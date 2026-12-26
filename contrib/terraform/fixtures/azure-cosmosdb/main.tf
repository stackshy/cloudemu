resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-cosmosdb"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_cosmosdb_account" "account" {
  name                = "cloudemu-tf-cosmos"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  offer_type          = "Standard"
  kind                = "GlobalDocumentDB"
  tags                = { env = var.tag_value }

  consistency_policy {
    consistency_level = "Session"
  }

  geo_location {
    location          = azurerm_resource_group.rg.location
    failover_priority = 0
  }
}

resource "azurerm_cosmosdb_sql_database" "db" {
  name                = "cloudemu-tf-db"
  resource_group_name = azurerm_resource_group.rg.name
  account_name        = azurerm_cosmosdb_account.account.name
}

resource "azurerm_cosmosdb_sql_container" "items" {
  name                = "cloudemu-tf-items"
  resource_group_name = azurerm_resource_group.rg.name
  account_name        = azurerm_cosmosdb_account.account.name
  database_name       = azurerm_cosmosdb_sql_database.db.name
  partition_key_paths = ["/pk"]
  default_ttl         = var.tag_value == "v1" ? 3600 : 7200

  unique_key {
    paths = ["/email"]
  }
}
