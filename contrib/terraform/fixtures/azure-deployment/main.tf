resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-deployment"
  location = "eastus"
}

resource "azurerm_resource_group_template_deployment" "network" {
  name                = "cloudemu-tf-network"
  resource_group_name = azurerm_resource_group.rg.name
  deployment_mode     = "Incremental"

  template_content = jsonencode({
    "$schema"      = "https://schema.management.azure.com/schemas/2019-04-01/deploymentTemplate.json#"
    contentVersion = "1.0.0.0"
    parameters = {
      env = { type = "String" }
    }
    resources = [{
      type       = "Microsoft.Network/virtualNetworks"
      apiVersion = "2023-09-01"
      name       = "cloudemu-tf-vnet"
      location   = "eastus"
      tags       = { env = "[parameters('env')]" }
      properties = {
        addressSpace = { addressPrefixes = ["10.71.0.0/16"] }
      }
    }]
    outputs = {
      vnetId = {
        type  = "String"
        value = "[resourceId('Microsoft.Network/virtualNetworks', 'cloudemu-tf-vnet')]"
      }
    }
  })

  parameters_content = jsonencode({
    env = { value = var.tag_value }
  })

  tags = { env = var.tag_value }
}

output "vnet_id" {
  value = jsondecode(azurerm_resource_group_template_deployment.network.output_content).vnetId.value
}
