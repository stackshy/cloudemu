package aps

import (
	"context"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// opAnomalyDetector scopes a CreateAnomalyDetector client token.
const opAnomalyDetector = "anomaly-detector"

// detectorIDPrefix is the AWS-assigned prefix on an anomaly detector id.
const detectorIDPrefix = "ad-"

// Anomaly detector defaults and limits from the APS service model.
const (
	maxDetectorAliasLen     = 64
	defaultDetectorInterval = 60
	minDetectorInterval     = 30
	maxDetectorInterval     = 86400
	defaultShingleSize      = 8
	minShingleSize          = 2
	maxShingleSize          = 1024
	defaultSampleSize       = 256
	minSampleSize           = 256
	maxSampleSize           = 1024
	maxDetectorQueryLen     = 8192
	maxDetectorLabels       = 140
	maxDetectorLabelLen     = 7168
)

// aggregatedQueryPattern matches a PromQL query wrapped in one of the
// aggregation operators a Random Cut Forest query must use.
var aggregatedQueryPattern = regexp.MustCompile(
	`(?i)^[\s(]*(avg|count|group|max|min|quantile|stddev|stdvar|sum)\s*(\(|(by|without)\s*\()`)

func (m *Mock) viewDetector(d *driver.AnomalyDetector) *driver.AnomalyDetector {
	out := copyDetector(d)
	out.Status = m.observe(d.Status, d.Updated, d.ModifiedAt)

	return &out
}

// CreateAnomalyDetector creates an anomaly detector under a workspace, directly
// in the ACTIVE state. A repeated ClientToken returns the detector it created.
func (m *Mock) CreateAnomalyDetector(ctx context.Context, in *driver.CreateAnomalyDetectorInput) (*driver.AnomalyDetector, error) {
	if err := checkClientToken(ctx, in.ClientToken); err != nil {
		return nil, err
	}

	if err := checkAlias(in.Alias, maxDetectorAliasLen); err != nil {
		return nil, err
	}

	if err := checkDetectorSettings(&in.AnomalyDetectorSettings); err != nil {
		return nil, err
	}

	if err := checkTags(in.Tags); err != nil {
		return nil, err
	}

	token := idempotency.Scoped(in.ClientToken, opAnomalyDetector, in.WorkspaceID)

	return idempotency.Do(ctx, m.rgTokens, token, m.now(),
		func(ctx context.Context, id string) (*driver.AnomalyDetector, error) {
			return m.DescribeAnomalyDetector(ctx, in.WorkspaceID, id)
		},
		func() (*driver.AnomalyDetector, error) { return m.createDetector(in) },
		func(d *driver.AnomalyDetector) string { return d.DetectorID })
}

func (m *Mock) createDetector(in *driver.CreateAnomalyDetectorInput) (*driver.AnomalyDetector, error) {
	var result *driver.AnomalyDetector

	err := m.changeWorkspace(in.WorkspaceID, func(w *driver.Workspace) error {
		now := m.now()
		id := detectorIDPrefix + idgen.UUID()
		d := driver.AnomalyDetector{
			DetectorID: id,
			Arn: idgen.AWSARN("aps", m.opts.Region, m.opts.AccountID,
				kindAnomalyDetector+"/"+in.WorkspaceID+"/"+id),
			Alias:     in.Alias,
			Status:    driver.StatusActive,
			CreatedAt: now,
			Tags:      maps.Clone(in.Tags),
		}
		applyDetectorSettings(&d, &in.AnomalyDetectorSettings, now)

		if w.AnomalyDetectors == nil {
			w.AnomalyDetectors = map[string]driver.AnomalyDetector{}
		}

		w.AnomalyDetectors[id] = d
		result = m.viewDetector(&d)

		return nil
	})

	return result, err
}

// PutAnomalyDetector replaces every setting of an anomaly detector; the alias,
// arn, createdAt and tags stay. AWS documents that it also creates a missing
// detector, but not what alias (a required member it does not accept) that
// detector would have, so an unknown id is a ResourceNotFoundException here.
func (m *Mock) PutAnomalyDetector(ctx context.Context, in *driver.PutAnomalyDetectorInput) (*driver.AnomalyDetector, error) {
	if err := checkClientToken(ctx, ""); err != nil {
		return nil, err
	}

	if err := checkDetectorSettings(&in.AnomalyDetectorSettings); err != nil {
		return nil, err
	}

	return updateOnce(ctx, m, []string{"put-anomaly-detector", in.WorkspaceID, in.DetectorID},
		func() (*driver.AnomalyDetector, error) {
			return m.DescribeAnomalyDetector(ctx, in.WorkspaceID, in.DetectorID)
		},
		func() (*driver.AnomalyDetector, error) { return m.replaceDetector(in) })
}

func (m *Mock) replaceDetector(in *driver.PutAnomalyDetectorInput) (*driver.AnomalyDetector, error) {
	var result *driver.AnomalyDetector

	err := m.changeWorkspace(in.WorkspaceID, func(w *driver.Workspace) error {
		d, ok := w.AnomalyDetectors[in.DetectorID]
		if !ok {
			return detectorNotFound(in.WorkspaceID, in.DetectorID)
		}

		applyDetectorSettings(&d, &in.AnomalyDetectorSettings, m.now())
		d.Updated = true
		w.AnomalyDetectors[in.DetectorID] = d
		result = m.viewDetector(&d)

		return nil
	})

	return result, err
}

// applyDetectorSettings writes checked settings to d, filling in the defaults.
func applyDetectorSettings(d *driver.AnomalyDetector, in *driver.AnomalyDetectorSettings, now time.Time) {
	d.EvaluationIntervalInSeconds = defaultDetectorInterval
	setIfPresent(&d.EvaluationIntervalInSeconds, in.EvaluationIntervalInSeconds)

	d.MissingDataAction = copyMissingData(in.MissingDataAction)
	d.Labels = maps.Clone(in.Labels)
	d.Configuration = copyForest(in.Configuration)
	d.ModifiedAt = now

	if d.Configuration.ShingleSize == nil {
		size := int32(defaultShingleSize)
		d.Configuration.ShingleSize = &size
	}

	if d.Configuration.SampleSize == nil {
		size := int32(defaultSampleSize)
		d.Configuration.SampleSize = &size
	}
}

// DescribeAnomalyDetector returns a copy of an anomaly detector.
func (m *Mock) DescribeAnomalyDetector(_ context.Context, workspaceID, detectorID string) (*driver.AnomalyDetector, error) {
	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}

	d, ok := w.AnomalyDetectors[detectorID]
	if !ok {
		return nil, detectorNotFound(workspaceID, detectorID)
	}

	return m.viewDetector(&d), nil
}

// DeleteAnomalyDetector removes an anomaly detector from a workspace.
func (m *Mock) DeleteAnomalyDetector(ctx context.Context, workspaceID, detectorID string) error {
	if err := checkClientToken(ctx, ""); err != nil {
		return err
	}

	return m.changeWorkspace(workspaceID, func(w *driver.Workspace) error {
		if _, ok := w.AnomalyDetectors[detectorID]; !ok {
			return detectorNotFound(workspaceID, detectorID)
		}

		delete(w.AnomalyDetectors, detectorID)

		return nil
	})
}

// ListAnomalyDetectors returns a deterministic page of a workspace's anomaly
// detectors, optionally only those with the given alias.
func (m *Mock) ListAnomalyDetectors(
	_ context.Context, workspaceID, alias string, page driver.Page,
) (detectors []driver.AnomalyDetector, nextToken string, err error) {
	if pageErr := checkPage(page); pageErr != nil {
		return nil, "", pageErr
	}

	if alias != "" {
		if aliasErr := checkAlias(alias, maxDetectorAliasLen); aliasErr != nil {
			return nil, "", aliasErr
		}
	}

	w, err := m.getWorkspace(workspaceID)
	if err != nil {
		return nil, "", err
	}

	filtered := make([]driver.AnomalyDetector, 0, len(w.AnomalyDetectors))

	for _, id := range slices.Sorted(maps.Keys(w.AnomalyDetectors)) {
		d := w.AnomalyDetectors[id]
		if alias == "" || d.Alias == alias {
			filtered = append(filtered, *m.viewDetector(&d))
		}
	}

	start, end, next := paginate(len(filtered), page)

	return filtered[start:end], next, nil
}

func checkDetectorSettings(in *driver.AnomalyDetectorSettings) error {
	if in.Configuration == nil {
		return validation("configuration", "configuration must have a randomCutForest")
	}

	err := checkRange("evaluationIntervalInSeconds", in.EvaluationIntervalInSeconds, minDetectorInterval, maxDetectorInterval)
	if err != nil {
		return err
	}

	if a := in.MissingDataAction; a != nil && (a.MarkAsAnomaly == nil) == (a.Skip == nil) {
		return validation("missingDataAction", "missingDataAction must have exactly one of markAsAnomaly and skip")
	}

	if err := checkDetectorLabels(in.Labels); err != nil {
		return err
	}

	return checkForest(in.Configuration)
}

func checkDetectorLabels(labels map[string]string) error {
	if len(labels) > maxDetectorLabels {
		return validation("labels", "labels must have at most %d entries", maxDetectorLabels)
	}

	for name, value := range labels {
		if !isLabelName(name) || strings.HasPrefix(name, "__") || len(name) > maxDetectorLabelLen {
			return validation("labels", "invalid label name %q", name)
		}

		if value == "" || utf8.RuneCountInString(value) > maxDetectorLabelLen {
			return validation("labels", "the value of label %q must be 1 to %d characters long", name, maxDetectorLabelLen)
		}
	}

	return nil
}

func checkForest(f *driver.RandomCutForest) error {
	switch {
	case f.Query == "" || utf8.RuneCountInString(f.Query) > maxDetectorQueryLen:
		return validation("query", "query must be 1 to %d characters long", maxDetectorQueryLen)
	case !aggregatedQueryPattern.MatchString(f.Query):
		return validation("query", "query must be wrapped by one of the aggregation operators avg, count, group, max, min, "+
			"quantile, stddev, stdvar and sum")
	}

	if err := checkRange("shingleSize", f.ShingleSize, minShingleSize, maxShingleSize); err != nil {
		return err
	}

	if err := checkRange("sampleSize", f.SampleSize, minSampleSize, maxSampleSize); err != nil {
		return err
	}

	if err := checkIgnore("ignoreNearExpectedFromAbove", f.IgnoreNearExpectedFromAbove); err != nil {
		return err
	}

	return checkIgnore("ignoreNearExpectedFromBelow", f.IgnoreNearExpectedFromBelow)
}

func checkIgnore(field string, i *driver.IgnoreNearExpected) error {
	if i == nil {
		return nil
	}

	if (i.Amount == nil) == (i.Ratio == nil) {
		return validation(field, "%s must have exactly one of amount and ratio", field)
	}

	for _, v := range []*float64{i.Amount, i.Ratio} {
		// The negated comparison also rejects NaN.
		if v != nil && (!(*v >= 0) || math.IsInf(*v, 0)) {
			return validation(field, "%s must be a non-negative number", field)
		}
	}

	return nil
}
