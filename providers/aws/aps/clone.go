package aps

import (
	"maps"
	"slices"

	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// clone returns a pointer to a shallow copy of *p, or nil for nil.
func clone[T any](p *T) *T {
	if p == nil {
		return nil
	}

	out := *p

	return &out
}

// copyWorkspace returns an alias-free copy of a workspace so callers cannot
// mutate stored state through the result.
func copyWorkspace(w *driver.Workspace) driver.Workspace {
	out := *w
	out.Tags = maps.Clone(w.Tags)
	out.AlertManager = clone(w.AlertManager)
	out.Logging = clone(w.Logging)
	out.Policy = clone(w.Policy)
	out.QueryLogging = copyQueryLogging(w.QueryLogging)
	out.Configuration = copyConfiguration(w.Configuration)

	out.RuleGroups = maps.Clone(w.RuleGroups)
	for k := range out.RuleGroups {
		ns := out.RuleGroups[k]
		ns.Tags = maps.Clone(ns.Tags)
		out.RuleGroups[k] = ns
	}

	out.AnomalyDetectors = maps.Clone(w.AnomalyDetectors)
	for k := range out.AnomalyDetectors {
		d := out.AnomalyDetectors[k]
		out.AnomalyDetectors[k] = copyDetector(&d)
	}

	return out
}

func copyQueryLogging(q *driver.QueryLoggingConfiguration) *driver.QueryLoggingConfiguration {
	out := clone(q)
	if out != nil {
		out.Destinations = copyDestinations(q.Destinations)
	}

	return out
}

func copyDestinations(in []driver.QueryLoggingDestination) []driver.QueryLoggingDestination {
	out := slices.Clone(in)
	for i := range out {
		out[i].QSPThreshold = clone(in[i].QSPThreshold)
	}

	return out
}

func copyConfiguration(c *driver.WorkspaceConfiguration) *driver.WorkspaceConfiguration {
	out := clone(c)
	if out != nil {
		out.LimitsPerLabelSet = copyLimits(c.LimitsPerLabelSet)
	}

	return out
}

func copyLimits(in []driver.LabelSetLimit) []driver.LabelSetLimit {
	out := slices.Clone(in)
	for i := range out {
		out[i].LabelSet = maps.Clone(in[i].LabelSet)

		if out[i].Limits = clone(in[i].Limits); out[i].Limits != nil {
			out[i].Limits.MaxSeries = clone(in[i].Limits.MaxSeries)
		}
	}

	return out
}

func copyDetector(d *driver.AnomalyDetector) driver.AnomalyDetector {
	out := *d
	out.Labels = maps.Clone(d.Labels)
	out.Tags = maps.Clone(d.Tags)
	out.Configuration = copyForest(&d.Configuration)
	out.MissingDataAction = copyMissingData(d.MissingDataAction)

	return out
}

func copyMissingData(a *driver.MissingDataAction) *driver.MissingDataAction {
	out := clone(a)
	if out != nil {
		out.MarkAsAnomaly = clone(a.MarkAsAnomaly)
		out.Skip = clone(a.Skip)
	}

	return out
}

func copyForest(f *driver.RandomCutForest) driver.RandomCutForest {
	out := *f
	out.ShingleSize = clone(f.ShingleSize)
	out.SampleSize = clone(f.SampleSize)
	out.IgnoreNearExpectedFromAbove = copyIgnore(f.IgnoreNearExpectedFromAbove)
	out.IgnoreNearExpectedFromBelow = copyIgnore(f.IgnoreNearExpectedFromBelow)

	return out
}

func copyIgnore(i *driver.IgnoreNearExpected) *driver.IgnoreNearExpected {
	out := clone(i)
	if out != nil {
		out.Amount = clone(i.Amount)
		out.Ratio = clone(i.Ratio)
	}

	return out
}

// copyScraper returns an alias-free copy of a scraper.
func copyScraper(s *driver.Scraper) driver.Scraper {
	out := *s
	out.Tags = maps.Clone(s.Tags)
	out.Source = copySource(s.Source)
	out.Destination = copyDestination(s.Destination)
	out.Exporters = copyExporters(s.Exporters)
	out.RoleConfiguration = clone(s.RoleConfiguration)
	out.Logging = clone(s.Logging)

	if s.Logging != nil {
		out.Logging.Components = copyComponents(s.Logging.Components)
	}

	return out
}

func copySource(s driver.ScraperSource) driver.ScraperSource {
	out := driver.ScraperSource{EKS: clone(s.EKS), VPC: clone(s.VPC)}

	if out.EKS != nil {
		out.EKS.SubnetIDs = slices.Clone(s.EKS.SubnetIDs)
		out.EKS.SecurityGroupIDs = slices.Clone(s.EKS.SecurityGroupIDs)
	}

	if out.VPC != nil {
		out.VPC.SubnetIDs = slices.Clone(s.VPC.SubnetIDs)
		out.VPC.SecurityGroupIDs = slices.Clone(s.VPC.SecurityGroupIDs)
	}

	return out
}

func copyDestination(d driver.ScraperDestination) driver.ScraperDestination {
	return driver.ScraperDestination{AMP: clone(d.AMP), CloudWatch: clone(d.CloudWatch)}
}

func copyExporters(in []driver.ScraperExporter) []driver.ScraperExporter {
	out := slices.Clone(in)
	for i := range out {
		out[i].OpenSearch = clone(in[i].OpenSearch)
		out[i].Kafka = clone(in[i].Kafka)
	}

	return out
}

func copyComponents(in []driver.ScraperComponent) []driver.ScraperComponent {
	out := slices.Clone(in)
	for i := range out {
		out[i].Options = maps.Clone(in[i].Options)
	}

	return out
}
