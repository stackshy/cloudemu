terraform {
  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.0"
    }
  }
}

# The test creates an EKS cluster on serve and passes its endpoint, CA and a
# token, as a user's pipeline passes them from aws eks describe-cluster.
variable "host" {
  type        = string
  description = "EKS cluster endpoint on serve's Kubernetes listener"
}

variable "cluster_ca_certificate" {
  type        = string
  description = "PEM CA of the cluster endpoint"
}

variable "token" {
  type        = string
  sensitive   = true
  description = "Bearer token; serve does not check it without --enforce-auth"
}

variable "tag_value" {
  type        = string
  description = "Label value the lifecycle test changes to drive an in-place update"
}

provider "kubernetes" {
  host                   = var.host
  cluster_ca_certificate = var.cluster_ca_certificate
  token                  = var.token
}
