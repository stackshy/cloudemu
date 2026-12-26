# Resources whose changes the APIs refuse with 400, 409 or 412: a bucket with a
# retention policy, and a disk that stays attached until its instance is gone.
# The provider retries by those statuses.
resource "google_storage_bucket" "retained" {
  name          = "cloudemu-tf-gcp-conflicts"
  location      = "US"
  force_destroy = true
  labels        = { env = var.tag_value }

  retention_policy {
    retention_period = 60
  }
}

resource "google_compute_network" "net" {
  name                    = "cloudemu-tf-conflicts-net"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "subnet" {
  name          = "cloudemu-tf-conflicts-subnet"
  region        = "us-central1"
  network       = google_compute_network.net.id
  ip_cidr_range = "10.60.1.0/24"
}

resource "google_compute_disk" "data" {
  name   = "cloudemu-tf-conflicts-data"
  zone   = "us-central1-a"
  type   = "pd-standard"
  size   = 10
  labels = { env = var.tag_value }
}

resource "google_compute_instance" "vm" {
  name         = "cloudemu-tf-conflicts-vm"
  zone         = "us-central1-a"
  machine_type = "e2-micro"
  labels       = { env = var.tag_value }

  boot_disk {
    initialize_params {
      image = "debian-cloud/debian-12"
    }
  }

  attached_disk {
    source = google_compute_disk.data.self_link
  }

  network_interface {
    subnetwork = google_compute_subnetwork.subnet.id
  }
}
