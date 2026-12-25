package cloudemu

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/internal/servetest"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestLibraryCountersPerInstance (row L04, library/counters-per-instance)
// builds two providers of one cloud in one process and creates template t in
// each. Each provider is its own emulator, so both report version 1, as AWS
// does.
func TestLibraryCountersPerInstance(t *testing.T) {
	gap := &servetest.Gap{Issues: []string{"A11"}, Symptom: `version \d+, want 1`}

	servetest.Expect(t, gap, "library/counters-per-instance", func() error {
		clouds := []struct {
			name string
			newC func() computedriver.Compute
		}{
			{"azure", func() computedriver.Compute { return NewAzure().VirtualMachines }},
			{"gcp", func() computedriver.Compute { return NewGCP().GCE }},
		}

		for _, c := range clouds {
			if err := templateVersionInTwoInstances(c.name, c.newC); err != nil {
				return err
			}
		}

		return nil
	})
}

// templateVersionInTwoInstances creates template t in two fresh providers and
// reports the first one whose version is not 1.
func templateVersionInTwoInstances(cloud string, newC func() computedriver.Compute) error {
	ctx := context.Background()

	for i := 1; i <= 2; i++ {
		tmpl, err := newC().CreateLaunchTemplate(ctx, computedriver.LaunchTemplateConfig{Name: "t"})
		if err != nil {
			return fmt.Errorf("%s instance %d: %w", cloud, i, err)
		}

		if tmpl.Version != 1 {
			return fmt.Errorf("%s instance %d: version %d, want 1", cloud, i, tmpl.Version)
		}
	}

	return nil
}
