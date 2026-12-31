package gcs

import "context"

// ServiceAgentEmail is the service account Cloud Storage acts as in project,
// named by the project's number.
func (m *Mock) ServiceAgentEmail(_ context.Context, project string) (string, error) {
	return "service-" + m.projectNumber(project) + "@gs-project-accounts.iam.gserviceaccount.com", nil
}
