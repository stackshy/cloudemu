resource "databricks_directory" "dir" {
  path = "/Shared/cloudemu-tf"
}

resource "databricks_workspace_file" "file" {
  path           = "${databricks_directory.dir.path}/settings.txt"
  content_base64 = base64encode("env=dev")
}

resource "databricks_dbfs_file" "file" {
  path           = "/cloudemu-tf/data.csv"
  content_base64 = base64encode("id,name")
}

resource "databricks_repo" "repo" {
  url          = "https://github.com/example/cloudemu-tf.git"
  git_provider = "gitHub"
  path         = "/Repos/cloudemu-tf/repo"
  branch       = "release-${var.tag_value}"
}
