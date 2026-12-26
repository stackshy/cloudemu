# Services that record the operations of their create, update and delete
# themselves.

resource "google_datastream_connection_profile" "profile" {
  connection_profile_id = "cloudemu-tf-lro-profile"
  location              = "us-central1"
  display_name          = "cloudemu lifecycle"
  labels                = { env = var.tag_value }

  gcs_profile {
    bucket    = "cloudemu-tf-lro-target"
    root_path = "/changes"
  }
}

resource "google_certificate_manager_certificate" "certificate" {
  name   = "cloudemu-tf-lro-certificate"
  labels = { env = var.tag_value }

  managed {
    domains = ["lro.cloudemu.example"]
  }
}

resource "google_api_gateway_api" "api" {
  provider     = google-beta
  api_id       = "cloudemu-tf-lro-api"
  display_name = "cloudemu lifecycle"
  labels       = { env = var.tag_value }
}

resource "google_privateca_ca_pool" "pool" {
  name     = "cloudemu-tf-lro-pool"
  location = "us-central1"
  tier     = "DEVOPS"
  labels   = { env = var.tag_value }
}

resource "google_workflows_workflow" "workflow" {
  name                = "cloudemu-tf-lro-workflow"
  region              = "us-central1"
  description         = "cloudemu lifecycle"
  deletion_protection = false
  labels              = { env = var.tag_value }

  source_contents = <<-EOT
    main:
      steps:
        - finish:
            return: "done"
  EOT
}
