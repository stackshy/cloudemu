resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-eventhub"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_eventhub_namespace" "ns" {
  name                = "cloudemu-tf-ehns"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  sku                 = "Standard"
  capacity            = 1
  tags                = { env = var.tag_value }
}

resource "azurerm_eventhub" "hub" {
  name              = "cloudemu-tf-hub"
  namespace_id      = azurerm_eventhub_namespace.ns.id
  partition_count   = 2
  message_retention = 1
}

resource "azurerm_eventhub_consumer_group" "cg" {
  name                = "cloudemu-tf-cg"
  namespace_name      = azurerm_eventhub_namespace.ns.name
  eventhub_name       = azurerm_eventhub.hub.name
  resource_group_name = azurerm_resource_group.rg.name
}
