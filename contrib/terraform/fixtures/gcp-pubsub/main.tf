resource "google_pubsub_schema" "order" {
  name       = "cloudemu-tf-order"
  type       = "AVRO"
  definition = "{\"type\":\"record\",\"name\":\"Order\",\"fields\":[{\"name\":\"id\",\"type\":\"string\"}]}"
}

resource "google_pubsub_topic" "orders" {
  name                       = "cloudemu-tf-orders"
  labels                     = { env = var.tag_value }
  message_retention_duration = "86600s"

  schema_settings {
    schema   = google_pubsub_schema.order.id
    encoding = "JSON"
  }
}

resource "google_pubsub_topic" "dead" {
  name = "cloudemu-tf-orders-dead"
}

resource "google_pubsub_subscription" "orders" {
  name   = "cloudemu-tf-orders-sub"
  topic  = google_pubsub_topic.orders.id
  labels = { env = var.tag_value }

  ack_deadline_seconds       = 20
  message_retention_duration = "1200s"
  retain_acked_messages      = true
  enable_message_ordering    = true
  filter                     = "attributes.kind = \"order\""

  expiration_policy {
    ttl = "2678400s"
  }

  retry_policy {
    minimum_backoff = "10s"
    maximum_backoff = "60s"
  }

  dead_letter_policy {
    dead_letter_topic     = google_pubsub_topic.dead.id
    max_delivery_attempts = 10
  }
}

resource "google_pubsub_subscription" "push" {
  name  = "cloudemu-tf-orders-push"
  topic = google_pubsub_topic.orders.id

  push_config {
    push_endpoint = "https://push.example.com/${var.tag_value}"
    attributes    = { "x-goog-version" = "v1" }
  }
}
