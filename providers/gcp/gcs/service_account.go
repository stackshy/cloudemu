package gcs

import "context"

// ServiceAccountEmailGCS returns the address of the project's Cloud Storage
// service account. Every project has the one number that its buckets report.
func (*Mock) ServiceAccountEmailGCS(context.Context, string) (string, error) {
	return "service-" + aclProjectNumber + "@gs-project-accounts.iam.gserviceaccount.com", nil
}
