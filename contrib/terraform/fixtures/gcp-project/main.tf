resource "google_project" "project" {
  project_id      = "cloudemu-tf-project"
  name            = "CloudEmu TF Project"
  org_id          = "123456789012"
  deletion_policy = "DELETE"
  labels          = { env = var.tag_value }
}

resource "google_pubsub_topic" "topic" {
  project = google_project.project.project_id
  name    = "gcp-project-topic"
}
