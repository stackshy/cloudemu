terraform {
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "~> 4.14"
    }
  }
}

variable "metadata_host" {
  type        = string
  description = "CloudEmu Azure listener as host:port; azurerm reads every endpoint from its metadata document"
}

variable "subscription_id" {
  type        = string
  description = "Subscription the CloudEmu Azure listener serves"
}

variable "tag_value" {
  type        = string
  description = "Tag value the lifecycle test changes to drive an in-place update"
}

# Any credentials work: CloudEmu does not check them without --enforce-auth.
# It reads storage accounts through ARM only: the test's certificate covers the
# table host (<account>.table.core.windows.net), not the blob and queue hosts.
provider "azurerm" {
  features {
    storage {
      data_plane_available = false
    }
  }

  metadata_host                   = var.metadata_host
  subscription_id                 = var.subscription_id
  tenant_id                       = "11111111-1111-1111-1111-111111111111"
  client_id                       = "00000000-0000-0000-0000-000000000001"
  client_secret                   = "test"
  resource_provider_registrations = "none"
}
