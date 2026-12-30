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

resource "azurerm_storage_container" "data" {
  name               = "data"
  storage_account_id = azurerm_storage_account.sa.id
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

# Users sign in with Microsoft Entra ID. The update step turns the local
# accounts off, and with them the admin kubeconfig.
resource "azurerm_kubernetes_cluster" "entra" {
  name                              = "cloudemu-tf-entra"
  resource_group_name               = azurerm_resource_group.rg.name
  location                          = azurerm_resource_group.rg.location
  dns_prefix                        = "cloudemu-tf-entra"
  role_based_access_control_enabled = true
  local_account_disabled            = var.tag_value != "v1"
  tags                              = { env = var.tag_value }

  azure_active_directory_role_based_access_control {
    tenant_id              = "11111111-1111-1111-1111-111111111111"
    admin_group_object_ids = ["55555555-5555-5555-5555-555555555555"]
    azure_rbac_enabled     = true
  }

  default_node_pool {
    name       = "system"
    node_count = 1
    vm_size    = "Standard_D2s_v5"

    upgrade_settings {
      max_surge = "10%"
    }
  }

  identity {
    type = "SystemAssigned"
  }
}
