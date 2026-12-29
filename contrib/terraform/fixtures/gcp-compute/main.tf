resource "google_compute_network" "net" {
  name                    = "cloudemu-tf-compute-net"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "subnet" {
  name          = "cloudemu-tf-compute-subnet"
  region        = "us-central1"
  network       = google_compute_network.net.id
  ip_cidr_range = "10.60.0.0/24"
}

resource "google_compute_address" "ip" {
  name   = "cloudemu-tf-ip"
  region = "us-central1"
  labels = { env = var.tag_value }
}

resource "google_compute_disk" "data" {
  name   = "cloudemu-tf-data"
  zone   = "us-central1-a"
  type   = "pd-standard"
  size   = 20
  labels = { env = var.tag_value }
}

resource "google_compute_instance" "vm" {
  name         = "cloudemu-tf-vm"
  zone         = "us-central1-a"
  machine_type = "e2-small"
  labels       = { env = var.tag_value }

  boot_disk {
    initialize_params {
      image = "debian-cloud/debian-12"
      size  = 10
    }
  }

  attached_disk {
    source = google_compute_disk.data.id
  }

  network_interface {
    subnetwork = google_compute_subnetwork.subnet.id

    access_config {
      nat_ip = google_compute_address.ip.address
    }
  }
}
