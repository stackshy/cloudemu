resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-core"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_storage_account" "sa" {
  name                     = "cloudemutfcore"
  resource_group_name      = azurerm_resource_group.rg.name
  location                 = azurerm_resource_group.rg.location
  account_tier             = "Standard"
  account_replication_type = "LRS"
  tags                     = { env = var.tag_value }
}

resource "azurerm_virtual_network" "vnet" {
  name                = "cloudemu-tf-vnet"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  address_space       = ["10.40.0.0/16"]
  tags                = { env = var.tag_value }
}

resource "azurerm_subnet" "subnet" {
  name                 = "cloudemu-tf-subnet"
  resource_group_name  = azurerm_resource_group.rg.name
  virtual_network_name = azurerm_virtual_network.vnet.name
  address_prefixes     = ["10.40.1.0/24"]
}

resource "azurerm_servicebus_namespace" "sb" {
  name                = "cloudemu-tf-bus"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  sku                 = "Standard"
  tags                = { env = var.tag_value }
}

resource "azurerm_servicebus_queue" "q" {
  name         = "cloudemu-tf-queue"
  namespace_id = azurerm_servicebus_namespace.sb.id
}

resource "azurerm_key_vault" "kv" {
  name                = "cloudemu-tf-kv"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  tenant_id           = "11111111-1111-1111-1111-111111111111"
  sku_name            = "standard"
  tags                = { env = var.tag_value }
}
