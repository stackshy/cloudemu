resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-events"
  location = "eastus"
}

resource "azurerm_container_registry" "acr" {
  name                = "cloudemutfevents"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  sku                 = "Standard"
  tags                = { env = var.tag_value }
}

resource "azurerm_kubernetes_cluster" "aks" {
  name                = "cloudemu-tf-aks"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  dns_prefix          = "cloudemutf"
  tags                = { env = var.tag_value }

  default_node_pool {
    name       = "default"
    node_count = 1
    vm_size    = "Standard_D2s_v3"

    upgrade_settings {
      max_surge = "10%"
    }
  }

  identity {
    type = "SystemAssigned"
  }
}

resource "azurerm_eventgrid_topic" "topic" {
  name                = "cloudemu-tf-topic"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  tags                = { env = var.tag_value }
}

resource "azurerm_servicebus_namespace" "sb" {
  name                = "cloudemu-tf-events-bus"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  sku                 = "Standard"
  tags                = { env = var.tag_value }
}

resource "azurerm_servicebus_queue" "q" {
  name               = "cloudemu-tf-orders"
  namespace_id       = azurerm_servicebus_namespace.sb.id
  max_delivery_count = 5
}

resource "azurerm_iothub" "devices" {
  name                = "cloudemu-tf-iothub"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  tags                = { env = var.tag_value }

  sku {
    name     = "S1"
    capacity = 1
  }
}
