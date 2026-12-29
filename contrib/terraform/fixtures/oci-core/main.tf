resource "oci_identity_compartment" "c" {
  compartment_id = local.tenancy
  name           = "cloudemu-tf"
  description    = "CloudEmu Terraform lifecycle"
  enable_delete  = true
  freeform_tags  = { env = var.tag_value }
  defined_tags   = { "Operations.CostCenter" = var.tag_value }
}

resource "oci_core_vcn" "vcn" {
  compartment_id = oci_identity_compartment.c.id
  cidr_blocks    = ["10.60.0.0/16"]
  display_name   = "cloudemu-tf-vcn"
  freeform_tags  = { env = var.tag_value }
  defined_tags   = { "Operations.CostCenter" = var.tag_value }
}

resource "oci_core_subnet" "subnet" {
  compartment_id = oci_identity_compartment.c.id
  vcn_id         = oci_core_vcn.vcn.id
  cidr_block     = "10.60.1.0/24"
  display_name   = "cloudemu-tf-subnet"
  freeform_tags  = { env = var.tag_value }
}

resource "oci_core_internet_gateway" "igw" {
  compartment_id = oci_identity_compartment.c.id
  vcn_id         = oci_core_vcn.vcn.id
  display_name   = "cloudemu-tf-igw"
  freeform_tags  = { env = var.tag_value }
}

resource "oci_core_route_table" "rt" {
  compartment_id = oci_identity_compartment.c.id
  vcn_id         = oci_core_vcn.vcn.id
  display_name   = "cloudemu-tf-rt"
  freeform_tags  = { env = var.tag_value }

  route_rules {
    destination       = "0.0.0.0/0"
    destination_type  = "CIDR_BLOCK"
    network_entity_id = oci_core_internet_gateway.igw.id
  }
}

data "oci_objectstorage_namespace" "ns" {
  compartment_id = local.tenancy
}

resource "oci_objectstorage_bucket" "bucket" {
  compartment_id = oci_identity_compartment.c.id
  namespace      = data.oci_objectstorage_namespace.ns.namespace
  name           = "cloudemu-tf-bucket"
  freeform_tags  = { env = var.tag_value }
}

resource "oci_ons_notification_topic" "topic" {
  compartment_id = oci_identity_compartment.c.id
  name           = "cloudemu-tf-topic"
  description    = "CloudEmu Terraform lifecycle"
  freeform_tags  = { env = var.tag_value }
}

resource "oci_logging_log_group" "logs" {
  compartment_id = oci_identity_compartment.c.id
  display_name   = "cloudemu-tf-logs"
  freeform_tags  = { env = var.tag_value }
}

resource "oci_monitoring_alarm" "latency" {
  compartment_id        = oci_identity_compartment.c.id
  metric_compartment_id = oci_identity_compartment.c.id
  display_name          = "cloudemu-tf-latency"
  namespace             = "cloudemu_tf"
  query                 = "Latency[5m].mean() > 80"
  pending_duration      = "PT5M"
  severity              = "CRITICAL"
  body                  = "Latency is high"
  destinations          = [oci_ons_notification_topic.topic.id]
  is_enabled            = true
  freeform_tags         = { env = var.tag_value }
}
