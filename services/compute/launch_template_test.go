package compute_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2"
	"github.com/stackshy/cloudemu/v2/providers/azure/virtualmachines"
	gcpcompute "github.com/stackshy/cloudemu/v2/providers/gcp/compute"
	"github.com/stackshy/cloudemu/v2/services/compute"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

// TestLaunchTemplateVersionStartsAtOnePerTemplate creates two templates
// through the portable API of each cloud in one process. Versions count per
// template, so each new template reports version 1, as AWS does.
func TestLaunchTemplateVersionStartsAtOnePerTemplate(t *testing.T) {
	a11 := &servetest.Gap{Issues: []string{"A11"}, Symptom: `version \d+, want 1`}

	tests := []struct {
		name string
		d    func(*config.Options) driver.Compute
		gap  *servetest.Gap
	}{
		{"aws", func(o *config.Options) driver.Compute { return ec2.New(o) }, nil},
		{"azure", func(o *config.Options) driver.Compute { return virtualmachines.New(o) }, a11},
		{"gcp", func(o *config.Options) driver.Compute { return gcpcompute.New(o) }, a11},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := compute.NewCompute(tt.d(config.NewOptions()))

			servetest.Expect(t, tt.gap, tt.name, func() error {
				return newTemplatesStartAtOne(c)
			})
		})
	}
}

func newTemplatesStartAtOne(c *compute.Compute) error {
	for _, name := range []string{"first", "second"} {
		tmpl, err := c.CreateLaunchTemplate(context.Background(), driver.LaunchTemplateConfig{Name: name})
		if err != nil {
			return fmt.Errorf("template %s: %w", name, err)
		}

		if tmpl.Version != 1 {
			return fmt.Errorf("template %s: version %d, want 1", name, tmpl.Version)
		}
	}

	return nil
}
