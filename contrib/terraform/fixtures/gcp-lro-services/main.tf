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

resource "google_cloudfunctions2_function" "function" {
  name     = "cloudemu-tf-lro-function"
  location = "us-central1"
  labels   = { env = var.tag_value }

  build_config {
    runtime     = "python312"
    entry_point = "hello"

    source {
      storage_source {
        bucket = "cloudemu-tf-lro-source"
        object = "function.zip"
      }
    }
  }

  # The update deploys a new revision of the function's service.
  service_config {
    available_memory      = "256M"
    timeout_seconds       = 60
    environment_variables = { STAGE = var.tag_value }
  }
}

resource "google_redis_instance" "redis" {
  name           = "cloudemu-tf-lro-redis"
  region         = "us-central1"
  tier           = "BASIC"
  memory_size_gb = 1
  labels         = { env = var.tag_value }
}

resource "google_artifact_registry_repository" "repository" {
  repository_id = "cloudemu-tf-lro-repo"
  location      = "us-central1"
  format        = "DOCKER"
  labels        = { env = var.tag_value }
}

resource "google_alloydb_cluster" "cluster" {
  cluster_id = "cloudemu-tf-lro-cluster"
  location   = "us-central1"
  labels     = { env = var.tag_value }

  network_config {
    network = "projects/cloudemu-local/global/networks/default"
  }
}

resource "google_eventarc_trigger" "trigger" {
  name            = "cloudemu-tf-lro-trigger"
  location        = "us-central1"
  service_account = "eventarc@cloudemu-local.iam.gserviceaccount.com"
  labels          = { env = var.tag_value }

  matching_criteria {
    attribute = "type"
    value     = "google.cloud.pubsub.topic.v1.messagePublished"
  }

  destination {
    cloud_run_service {
      service = google_cloud_run_v2_service.run.name
      region  = "us-central1"
    }
  }
}
