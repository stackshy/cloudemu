# Resources whose changes Azure refuses while another one uses them: a subnet and
# a public IP an interface holds, and a disk attached to a VM. The record set is
# created only if it does not exist, with If-None-Match. The provider retries or
# gives up by the status and code of the refusal.
resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-conflicts"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_virtual_network" "vnet" {
  name                = "cloudemu-tf-conflicts-vm-vnet"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  address_space       = ["10.83.0.0/16"]
  tags                = { env = var.tag_value }
}

resource "azurerm_subnet" "subnet" {
  name                 = "cloudemu-tf-conflicts-vm-subnet"
  resource_group_name  = azurerm_resource_group.rg.name
  virtual_network_name = azurerm_virtual_network.vnet.name
  address_prefixes     = ["10.83.1.0/24"]
}

resource "azurerm_network_interface" "nic" {
  name                = "cloudemu-tf-conflicts-vm-nic"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  tags                = { env = var.tag_value }

  ip_configuration {
    name                          = "ipconfig1"
    subnet_id                     = azurerm_subnet.subnet.id
    private_ip_address_allocation = "Dynamic"
    public_ip_address_id          = azurerm_public_ip.pip.id
  }
}

resource "azurerm_linux_virtual_machine" "vm" {
  name                            = "cloudemu-tf-conflicts-vm"
  resource_group_name             = azurerm_resource_group.rg.name
  location                        = azurerm_resource_group.rg.location
  size                            = "Standard_B1s"
  admin_username                  = "azureuser"
  admin_password                  = "Cloudemu-1234"
  disable_password_authentication = false
  network_interface_ids           = [azurerm_network_interface.nic.id]
  tags                            = { env = var.tag_value }

  os_disk {
    caching              = "ReadWrite"
    storage_account_type = "Standard_LRS"
  }

  source_image_reference {
    publisher = "Canonical"
    offer     = "0001-com-ubuntu-server-jammy"
    sku       = "22_04-lts"
    version   = "latest"
  }
}

resource "azurerm_public_ip" "pip" {
  name                = "cloudemu-tf-conflicts-pip"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  allocation_method   = "Static"
  sku                 = "Standard"
  tags                = { env = var.tag_value }
}

resource "azurerm_managed_disk" "data" {
  name                 = "cloudemu-tf-conflicts-data"
  resource_group_name  = azurerm_resource_group.rg.name
  location             = azurerm_resource_group.rg.location
  storage_account_type = "Standard_LRS"
  create_option        = "Empty"
  disk_size_gb         = 8
}

resource "azurerm_virtual_machine_data_disk_attachment" "data" {
  managed_disk_id    = azurerm_managed_disk.data.id
  virtual_machine_id = azurerm_linux_virtual_machine.vm.id
  lun                = 0
  caching            = "ReadWrite"
}

resource "azurerm_dns_zone" "zone" {
  name                = "conflicts.example.com"
  resource_group_name = azurerm_resource_group.rg.name
}

resource "azurerm_dns_a_record" "www" {
  name                = "www"
  zone_name           = azurerm_dns_zone.zone.name
  resource_group_name = azurerm_resource_group.rg.name
  ttl                 = 60
  records             = [azurerm_public_ip.pip.ip_address]
  tags                = { env = var.tag_value }
}
