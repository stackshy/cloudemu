# A KMS key whose material the provider wraps and imports. A plan after the
# restore steps shows a change if the imported state is lost.
resource "aws_kms_external_key" "imported" {
  description             = "CloudEmu imported key"
  deletion_window_in_days = 7
  enabled                 = true
  key_material_base64     = "Y2xvdWRlbXUta2V5LW1hdGVyaWFsLTMyLWJ5dGVzISE="

  tags = {
    env = var.tag_value
  }
}
