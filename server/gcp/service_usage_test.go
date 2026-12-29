package gcp_test

import (
	"slices"
	"testing"

	"github.com/stackshy/cloudemu/v2"
	gcpserver "github.com/stackshy/cloudemu/v2/server/gcp"
)

// TestServedAPIsAreEnabled: Service Usage reports every API a handler serves as
// enabled in a new project. gcloud and Terraform refuse to use a disabled one.
func TestServedAPIsAreEnabled(t *testing.T) {
	p := cloudemu.NewGCP()
	// Paths on the GCP port that belong to no API a project enables.
	noAPI := []string{"", "oauth2", "kubernetes", "longrunning"}

	for _, h := range gcpserver.Handlers(gcpserver.DriversFrom(p)) {
		for _, r := range h.Routes() {
			if slices.Contains(noAPI, r.Service) {
				continue
			}

			s, err := p.ServiceUsage.GetService(t.Context(), p.ProjectID, r.Service+".googleapis.com")
			if err != nil || s.State != "ENABLED" {
				t.Errorf("%T serves %s: %+v, %v; mark it served in providers/gcp/serviceusage/catalog/services.tsv", h, r.Service, s, err)
			}
		}
	}
}
