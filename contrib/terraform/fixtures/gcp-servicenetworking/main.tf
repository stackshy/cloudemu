resource "google_compute_network" "net" {
  name                    = "cloudemu-tf-sn-net"
  auto_create_subnetworks = false
}

resource "google_compute_global_address" "range" {
  name          = "cloudemu-tf-sn-range"
  purpose       = "VPC_PEERING"
  address_type  = "INTERNAL"
  prefix_length = 16
  network       = google_compute_network.net.id
  labels        = { env = var.tag_value }
}

resource "google_service_networking_connection" "conn" {
  network                 = google_compute_network.net.id
  service                 = "servicenetworking.googleapis.com"
  reserved_peering_ranges = [google_compute_global_address.range.name]
}
