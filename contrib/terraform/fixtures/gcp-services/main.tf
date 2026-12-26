resource "google_storage_bucket" "bucket" {
  name          = "cloudemu-tf-gcp-services"
  location      = "US"
  force_destroy = true
  labels        = { env = var.tag_value }

  versioning {
    enabled = true
  }
}

resource "google_pubsub_topic" "topic" {
  name   = "cloudemu-tf-services-topic"
  labels = { env = var.tag_value }
}

resource "google_pubsub_subscription" "sub" {
  name                 = "cloudemu-tf-services-sub"
  topic                = google_pubsub_topic.topic.id
  ack_deadline_seconds = 20
  labels               = { env = var.tag_value }
}

resource "google_sql_database_instance" "db" {
  name                = "cloudemu-tf-services-sql"
  database_version    = "POSTGRES_15"
  region              = "us-central1"
  deletion_protection = false

  settings {
    tier        = "db-f1-micro"
    user_labels = { env = var.tag_value }
  }
}

resource "google_container_cluster" "gke" {
  name                = "cloudemu-tf-gke"
  location            = "us-central1-a"
  initial_node_count  = 1
  deletion_protection = false
  resource_labels     = { env = var.tag_value }
}

resource "google_compute_firewall_policy" "policy" {
  parent      = "organizations/123456789012"
  short_name  = "cloudemu-tf-policy"
  description = var.tag_value
}
