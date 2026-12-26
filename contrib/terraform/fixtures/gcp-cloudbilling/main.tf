locals {
  master_account = "012345-567890-ABCDEF" # the account a fresh CloudEmu holds
}

resource "google_billing_subaccount" "sub" {
  display_name           = "cloudemu-tf-${var.tag_value}"
  master_billing_account = local.master_account
}

resource "google_billing_budget" "budget" {
  billing_account = google_billing_subaccount.sub.billing_account_id
  display_name    = "cloudemu-tf-${var.tag_value}"

  amount {
    specified_amount {
      currency_code = "USD"
      units         = "100"
    }
  }

  threshold_rules {
    threshold_percent = 0.5
  }
}

resource "google_project" "project" {
  name            = "cloudemu-tf-billing"
  project_id      = "cloudemu-tf-billing"
  billing_account = google_billing_subaccount.sub.billing_account_id
  deletion_policy = "DELETE"
  labels          = { env = var.tag_value }
}
