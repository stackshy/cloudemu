resource "google_compute_network" "net" {
  name                    = "cloudemu-tf-vm-net"
  auto_create_subnetworks = false
}

resource "google_compute_subnetwork" "subnet" {
  name          = "cloudemu-tf-vm-subnet"
  region        = "us-central1"
  network       = google_compute_network.net.id
  ip_cidr_range = "10.73.0.0/24"
}

resource "google_compute_firewall" "ssh" {
  name          = "cloudemu-tf-vm-ssh"
  network       = google_compute_network.net.id
  description   = var.tag_value
  source_ranges = ["10.73.0.0/16"]
  target_tags   = ["ssh"]

  allow {
    protocol = "tcp"
    ports    = ["22"]
  }
}

resource "google_compute_instance" "vm" {
  name         = "cloudemu-tf-net-vm"
  zone         = "us-central1-a"
  machine_type = "e2-small"
  tags         = ["ssh", var.tag_value]
  labels       = { env = var.tag_value }

  boot_disk {
    initialize_params {
      image = "debian-cloud/debian-12"
      size  = 10
    }
  }

  network_interface {
    subnetwork = google_compute_subnetwork.subnet.id
  }
}

# The network a new project has.
resource "google_compute_instance" "default_net" {
  name         = "cloudemu-tf-default-vm"
  zone         = "us-central1-a"
  machine_type = "e2-small"
  labels       = { env = var.tag_value }

  boot_disk {
    initialize_params {
      image = "debian-cloud/debian-12"
      size  = 10
    }
  }

  network_interface {
    network = "default"
  }
}
