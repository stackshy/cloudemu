resource "oci_identity_compartment" "c" {
  compartment_id = local.tenancy
  name           = "cloudemu-tf"
  description    = "CloudEmu Terraform lifecycle"
  enable_delete  = true
  freeform_tags  = { env = var.tag_value }
}

resource "oci_core_vcn" "vcn" {
  compartment_id = oci_identity_compartment.c.id
  cidr_blocks    = ["10.60.0.0/16"]
  display_name   = "cloudemu-tf-vcn"
  freeform_tags  = { env = var.tag_value }
}

resource "oci_core_subnet" "subnet" {
  compartment_id = oci_identity_compartment.c.id
  vcn_id         = oci_core_vcn.vcn.id
  cidr_block     = "10.60.1.0/24"
  display_name   = "cloudemu-tf-subnet"
  freeform_tags  = { env = var.tag_value }
}
