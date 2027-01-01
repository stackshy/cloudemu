# pubsub is enabled in a new project, cloudbuild is not.
resource "google_project_service" "served" {
  service                    = "pubsub.googleapis.com"
  disable_dependent_services = var.tag_value == "v1"
}

resource "google_project_service" "other" {
  service            = "cloudbuild.googleapis.com"
  disable_on_destroy = true
}
