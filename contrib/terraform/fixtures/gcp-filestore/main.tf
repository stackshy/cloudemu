resource "google_filestore_instance" "fs" {
  name     = "cloudemu-tf-filestore"
  location = "us-central1-b"
  tier     = "BASIC_HDD"
  labels   = { env = var.tag_value }

  file_shares {
    name        = "share1"
    capacity_gb = 1024
  }

  networks {
    network = "default"
    modes   = ["MODE_IPV4"]
  }
}
