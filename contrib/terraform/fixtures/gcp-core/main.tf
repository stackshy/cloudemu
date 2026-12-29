resource "google_storage_bucket" "bucket" {
  name          = "cloudemu-tf-gcp-core"
  location      = "US"
  force_destroy = true
  labels        = { env = var.tag_value }
}

resource "google_pubsub_topic" "topic" {
  name   = "cloudemu-tf-topic"
  labels = { env = var.tag_value }
}

resource "google_pubsub_subscription" "sub" {
  name   = "cloudemu-tf-sub"
  topic  = google_pubsub_topic.topic.id
  labels = { env = var.tag_value }
}

resource "google_compute_network" "net" {
  name                    = "cloudemu-tf-net"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "subnet" {
  name          = "cloudemu-tf-subnet"
  region        = "us-central1"
  network       = google_compute_network.net.id
  ip_cidr_range = "10.50.1.0/24"
}

resource "google_compute_firewall" "ssh" {
  name          = "cloudemu-tf-allow-ssh"
  network       = google_compute_network.net.name
  source_ranges = ["10.0.0.0/8"]

  allow {
    protocol = "tcp"
    ports    = ["22"]
  }
}

resource "google_sql_database_instance" "db" {
  name                = "cloudemu-tf-sql"
  database_version    = "POSTGRES_15"
  region              = "us-central1"
  deletion_protection = false

  settings {
    tier        = "db-f1-micro"
    user_labels = { env = var.tag_value }
  }
}
