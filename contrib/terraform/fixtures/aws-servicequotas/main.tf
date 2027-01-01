# An increase over the default of 5: the provider sends a quota request and
# keeps reading it by id until it is closed.
resource "aws_servicequotas_service_quota" "vpcs" {
  service_code = "vpc"
  quota_code   = "L-F678F1CE"
  value        = 12
}
