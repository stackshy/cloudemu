# The update changes the schema definition, which commits a new revision.
resource "google_pubsub_schema" "order" {
  name = "cloudemu-tf-order"
  type = "AVRO"
  definition = jsonencode({
    type = "record"
    name = "Order"
    doc  = var.tag_value
    fields = [
      { name = "id", type = "string" },
      { name = "count", type = "int" },
    ]
  })
}

resource "google_pubsub_topic" "orders" {
  name                       = "cloudemu-tf-orders"
  message_retention_duration = "86400s"
  labels                     = { env = var.tag_value }

  schema_settings {
    schema   = google_pubsub_schema.order.id
    encoding = "JSON"
  }
}
