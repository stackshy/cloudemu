# Services whose create, update and delete answer a long-running operation.

resource "google_cloud_run_v2_service" "run" {
  name                = "cloudemu-tf-lro-run"
  location            = "us-central1"
  deletion_protection = false
  labels              = { env = var.tag_value }

  template {
    containers {
      image = "us-docker.pkg.dev/cloudrun/container/hello"
    }
  }
}

resource "google_storage_bucket" "source" {
  name          = "cloudemu-tf-lro-source"
  location      = "US"
  force_destroy = true
}

resource "google_storage_bucket_object" "source" {
  name    = "function.zip"
  bucket  = google_storage_bucket.source.name
  content = "CloudEmu keeps the source of a function without a function engine"
}

resource "google_cloudfunctions2_function" "function" {
  name     = "cloudemu-tf-lro-function"
  location = "us-central1"
  labels   = { env = var.tag_value }

  build_config {
    runtime     = "python312"
    entry_point = "hello"

    source {
      storage_source {
        bucket = google_storage_bucket.source.name
        object = google_storage_bucket_object.source.name
      }
    }
  }

  service_config {
    available_memory = "256M"
    timeout_seconds  = 60
  }
}
