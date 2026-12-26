resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-kusto"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_kusto_cluster" "adx" {
  name                = "cloudemutfkusto"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  tags                = { env = var.tag_value }

  sku {
    name     = "Standard_D13_v2"
    capacity = 2
  }
}

resource "azurerm_kusto_database" "db" {
  name                = "cloudemu-tf-db"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  cluster_name        = azurerm_kusto_cluster.adx.name
  hot_cache_period    = "P7D"
  soft_delete_period  = "P31D"
}
