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

resource "azurerm_servicebus_queue" "queue" {
  name               = "cloudemu-tf-queue"
  namespace_id       = azurerm_servicebus_namespace.ns.id
  lock_duration      = "PT1M"
  max_delivery_count = 5
}

resource "azurerm_servicebus_topic" "topic" {
  name                = "cloudemu-tf-topic"
  namespace_id        = azurerm_servicebus_namespace.ns.id
  default_message_ttl = "P7D"
}

resource "azurerm_servicebus_subscription" "sub" {
  name               = "cloudemu-tf-sub"
  topic_id           = azurerm_servicebus_topic.topic.id
  max_delivery_count = 3
}

resource "azurerm_servicebus_subscription_rule" "rule" {
  name            = "cloudemu-tf-rule"
  subscription_id = azurerm_servicebus_subscription.sub.id
  filter_type     = "SqlFilter"
  sql_filter      = "env = '${var.tag_value}'"
}
