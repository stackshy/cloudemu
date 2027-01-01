package gcs

import "context"

// ServiceAccountEmailGCS returns the address of the project's Cloud Storage
// service account. It has the number that the project's buckets report.
func (m *Mock) ServiceAccountEmailGCS(_ context.Context, project string) (string, error) {
	return "service-" + m.projectNumber(project) + "@gs-project-accounts.iam.gserviceaccount.com", nil
}
