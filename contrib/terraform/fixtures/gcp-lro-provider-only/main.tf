# Services whose operations are answered by their own API.

resource "google_spanner_instance" "spanner" {
  name          = "cloudemu-tf-spanner"
  config        = "regional-us-central1"
  display_name  = "cloudemu tf spanner"
  num_nodes     = 1
  force_destroy = true
  labels        = { env = var.tag_value }
}

resource "google_container_cluster" "gke" {
  name                = "cloudemu-tf-lro-gke"
  location            = "us-central1-a"
  initial_node_count  = 1
  deletion_protection = false
  resource_labels     = { env = var.tag_value }
}

resource "google_dns_managed_zone" "zone" {
  name        = "cloudemu-tf-lro-zone"
  dns_name    = "cloudemu-tf-lro.test."
  description = "zone ${var.tag_value}"
  labels      = { env = var.tag_value }
}

resource "google_dns_record_set" "www" {
  managed_zone = google_dns_managed_zone.zone.name
  name         = "www.${google_dns_managed_zone.zone.dns_name}"
  type         = "A"
  ttl          = 300
  rrdatas      = ["192.0.2.10"]
}
