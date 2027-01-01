resource "kubernetes_namespace_v1" "ns" {
  metadata {
    name   = "cloudemu-tf"
    labels = { env = var.tag_value }
  }
}

resource "kubernetes_config_map_v1" "config" {
  metadata {
    name      = "cloudemu-tf-config"
    namespace = kubernetes_namespace_v1.ns.metadata[0].name
    labels    = { env = var.tag_value }
  }

  data = {
    greeting = "hello"
  }
}

resource "kubernetes_deployment_v1" "app" {
  metadata {
    name      = "cloudemu-tf-app"
    namespace = kubernetes_namespace_v1.ns.metadata[0].name
    labels    = { env = var.tag_value }
  }

  spec {
    replicas = 1

    selector {
      match_labels = { app = "cloudemu-tf" }
    }

    template {
      metadata {
        labels = { app = "cloudemu-tf" }
      }

      spec {
        container {
          name  = "app"
          image = "nginx:1.27"
        }
      }
    }
  }
}
