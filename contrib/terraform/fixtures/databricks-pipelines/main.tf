resource "databricks_pipeline" "orders" {
  name          = "cloudemu-tf-orders"
  storage       = "/cloudemu-tf/orders"
  configuration = { env = var.tag_value }

  cluster {
    label       = "default"
    num_workers = 1
  }

  library {
    notebook {
      path = "/Shared/orders"
    }
  }
}

resource "databricks_model_serving" "churn" {
  name = "cloudemu-tf-churn"

  config {
    served_entities {
      name                  = "churn"
      entity_name           = "models.churn"
      entity_version        = var.tag_value == "v1" ? "1" : "2"
      workload_size         = "Small"
      scale_to_zero_enabled = true
    }
  }

  tags {
    key   = "env"
    value = var.tag_value
  }
}
