resource "google_pubsub_topic" "topic" {
  name = "cloudemu-tf-asset-topic"
}

resource "google_cloud_asset_project_feed" "feed" {
  project         = "cloudemu-local"
  billing_project = "cloudemu-local"
  feed_id         = "cloudemu-tf-feed"
  content_type    = "RESOURCE"
  asset_types     = ["pubsub.googleapis.com/Topic"]

  feed_output_config {
    pubsub_destination {
      topic = google_pubsub_topic.topic.id
    }
  }

  condition {
    expression  = "!temporal_asset.deleted"
    title       = var.tag_value
    description = "Only live topics"
  }
}
