locals {
  updated = var.tag_value == "v2"
}

resource "google_firestore_database" "db" {
  name                              = "cloudemu-tf-firestore"
  location_id                       = "us-central1"
  type                              = "FIRESTORE_NATIVE"
  point_in_time_recovery_enablement = local.updated ? "POINT_IN_TIME_RECOVERY_ENABLED" : "POINT_IN_TIME_RECOVERY_DISABLED"
  deletion_policy                   = "DELETE"
}

resource "google_firestore_index" "by_state" {
  database   = google_firestore_database.db.name
  collection = "cities"

  fields {
    field_path = "state"
    order      = "ASCENDING"
  }

  fields {
    field_path = "population"
    order      = "DESCENDING"
  }
}

resource "google_firestore_field" "tags" {
  database   = google_firestore_database.db.name
  collection = "cities"
  field      = "tags"

  index_config {
    indexes {
      order = local.updated ? "DESCENDING" : "ASCENDING"
    }

    indexes {
      array_config = "CONTAINS"
    }
  }
}
