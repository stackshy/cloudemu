resource "databricks_secret_scope" "scope" {
  name = "cloudemu-tf-scope"
}

resource "databricks_secret" "password" {
  scope        = databricks_secret_scope.scope.name
  key          = "db-password"
  string_value = "hunter2"
}

resource "databricks_secret_acl" "readers" {
  scope      = databricks_secret_scope.scope.name
  principal  = "data-scientists"
  permission = "READ"
}

resource "databricks_token" "ci" {
  comment          = "cloudemu-tf"
  lifetime_seconds = 86400
}

resource "databricks_git_credential" "github" {
  git_provider          = "gitHub"
  git_username          = "octocat-${var.tag_value}"
  personal_access_token = "ghp_cloudemu"
}
