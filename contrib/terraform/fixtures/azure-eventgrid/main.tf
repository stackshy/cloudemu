resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-eventgrid"
  location = "eastus"
}

resource "azurerm_storage_account" "sa" {
  name                     = "cloudemutfeventgrid"
  resource_group_name      = azurerm_resource_group.rg.name
  location                 = azurerm_resource_group.rg.location
  account_tier             = "Standard"
  account_replication_type = "LRS"
}

resource "azurerm_eventgrid_domain" "domain" {
  name                = "cloudemu-tf-domain"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  tags                = { env = var.tag_value }
}

resource "azurerm_eventgrid_domain_topic" "orders" {
  name                = "orders"
  domain_name         = azurerm_eventgrid_domain.domain.name
  resource_group_name = azurerm_resource_group.rg.name
}

resource "azurerm_eventgrid_system_topic" "blobs" {
  name                = "cloudemu-tf-blobs"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  source_resource_id  = azurerm_storage_account.sa.id
  topic_type          = "Microsoft.Storage.StorageAccounts"
  tags                = { env = var.tag_value }
}

resource "azurerm_eventgrid_system_topic_event_subscription" "created" {
  name                 = "cloudemu-tf-created"
  system_topic         = azurerm_eventgrid_system_topic.blobs.name
  resource_group_name  = azurerm_resource_group.rg.name
  included_event_types = ["Microsoft.Storage.BlobCreated"]

  storage_queue_endpoint {
    storage_account_id = azurerm_storage_account.sa.id
    queue_name         = "blob-events"
  }
}

resource "azurerm_eventgrid_event_subscription" "writes" {
  name   = "cloudemu-tf-writes"
  scope  = azurerm_resource_group.rg.id
  labels = [var.tag_value]

  storage_queue_endpoint {
    storage_account_id = azurerm_storage_account.sa.id
    queue_name         = "group-events"
  }
}
