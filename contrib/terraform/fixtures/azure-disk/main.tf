resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-disk"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_managed_disk" "disk" {
  name                 = "cloudemu-tf-disk"
  resource_group_name  = azurerm_resource_group.rg.name
  location             = azurerm_resource_group.rg.location
  storage_account_type = "Standard_LRS"
  create_option        = "Empty"
  disk_size_gb         = 8
  tags                 = { env = var.tag_value }
}

resource "azurerm_snapshot" "snap" {
  name                = "cloudemu-tf-snapshot"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  create_option       = "Copy"
  source_uri          = azurerm_managed_disk.disk.id
  tags                = { env = var.tag_value }
}
