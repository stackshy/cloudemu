resource "azurerm_resource_group" "rg" {
  name     = "cloudemu-tf-servicebus"
  location = "eastus"
  tags     = { env = var.tag_value }
}

resource "azurerm_servicebus_namespace" "ns" {
  name                = "cloudemu-tf-sbns"
  resource_group_name = azurerm_resource_group.rg.name
  location            = azurerm_resource_group.rg.location
  sku                 = "Standard"
  tags                = { env = var.tag_value }
}

resource "azurerm_servicebus_queue" "q" {
  name               = "cloudemu-tf-orders"
  namespace_id       = azurerm_servicebus_namespace.ns.id
  max_delivery_count = 5
  lock_duration      = "PT1M"
}

resource "azurerm_servicebus_topic" "t" {
  name                  = "cloudemu-tf-events"
  namespace_id          = azurerm_servicebus_namespace.ns.id
  max_size_in_megabytes = 1024
  default_message_ttl   = "P1D"
}

resource "azurerm_servicebus_subscription" "s" {
  name               = "cloudemu-tf-audit"
  topic_id           = azurerm_servicebus_topic.t.id
  max_delivery_count = 3
  lock_duration      = "PT30S"
}

resource "azurerm_servicebus_subscription_rule" "sql" {
  name            = "cloudemu-tf-large"
  subscription_id = azurerm_servicebus_subscription.s.id
  filter_type     = "SqlFilter"
  sql_filter      = "amount > 100"
}

resource "azurerm_servicebus_subscription_rule" "correlation" {
  name            = "cloudemu-tf-eu"
  subscription_id = azurerm_servicebus_subscription.s.id
  filter_type     = "CorrelationFilter"

  correlation_filter {
    label = "eu"

    properties = {
      region = "eu-west"
    }
  }
}
