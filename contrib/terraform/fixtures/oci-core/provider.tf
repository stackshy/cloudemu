terraform {
  required_providers {
    oci = {
      source  = "oracle/oci"
      version = "~> 7.0"
    }
  }
}

variable "private_key_path" {
  type        = string
  description = "API signing key the test generates; serve does not check the signature"
}

variable "fingerprint" {
  type        = string
  description = "Fingerprint of the API signing key"
}

variable "tag_value" {
  type        = string
  description = "Tag value the lifecycle test changes to drive an in-place update"
}

locals {
  # serve's built-in tenancy, the root compartment.
  tenancy = "ocid1.tenancy.oc1..aaaaaaaacloudemulocaltenancy"
}

# The test points every SDK client the fixture uses at serve through
# CLIENT_HOST_OVERRIDES.
provider "oci" {
  tenancy_ocid     = local.tenancy
  user_ocid        = "ocid1.user.oc1..aaaaaaaacloudemuterraform"
  fingerprint      = var.fingerprint
  private_key_path = var.private_key_path
  region           = "us-ashburn-1"
}
