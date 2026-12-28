package cloudwatch

import (
	"context"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// The cores in this file hold the PutAnomalyDetector, DescribeAnomalyDetectors
// and DeleteAnomalyDetector logic. The query and the CBOR codecs both call them.

// anomalyDetectorStore is the AWS-local capability behind the anomaly
// detector operations.
type anomalyDetectorStore interface {
	PutAnomalyDetector(ctx context.Context, d mondriver.AnomalyDetector) error
	DescribeAnomalyDetectors(ctx context.Context) ([]mondriver.AnomalyDetector, error)
	DeleteAnomalyDetector(ctx context.Context, d mondriver.AnomalyDetector) error
}

// Anomaly detector types for DescribeAnomalyDetectors.
const (
	detectorTypeSingle = "SINGLE_METRIC"
	detectorTypeMath   = "METRIC_MATH"
)

// Limits from the API reference.
const (
	maxDetectorTypes          = 2
	maxDetectorPageSize       = 100
	errUnknownOperation       = "UnknownOperationException"
	errMsgDetectorDoesntExist = "The anomaly detector does not exist."
)

type singleMetricAnomalyDetectorCBR struct {
	AccountID  string         `cbor:"AccountId,omitempty"`
	Namespace  string         `cbor:"Namespace,omitempty"`
	MetricName string         `cbor:"MetricName,omitempty"`
	Dimensions []dimensionCBR `cbor:"Dimensions,omitempty"`
	Stat       string         `cbor:"Stat,omitempty"`
}

type metricMathAnomalyDetectorCBR struct {
	MetricDataQueries []metricDataQueryCBR `cbor:"MetricDataQueries,omitempty"`
}

type timeRangeCBR struct {
	StartTime *time.Time `cbor:"StartTime,omitempty"`
	EndTime   *time.Time `cbor:"EndTime,omitempty"`
}

type anomalyDetectorConfigurationCBR struct {
	ExcludedTimeRanges []timeRangeCBR `cbor:"ExcludedTimeRanges"`
	MetricTimezone     string         `cbor:"MetricTimezone,omitempty"`
}

type metricCharacteristicsCBR struct {
	PeriodicSpikes *bool `cbor:"PeriodicSpikes,omitempty"`
}

// anomalyDetectorInput is the shared PutAnomalyDetector and
// DeleteAnomalyDetector request. Delete ignores Configuration and
// MetricCharacteristics.
type anomalyDetectorInput struct {
	Namespace                   string                           `cbor:"Namespace,omitempty"`
	MetricName                  string                           `cbor:"MetricName,omitempty"`
	Dimensions                  []dimensionCBR                   `cbor:"Dimensions,omitempty"`
	Stat                        string                           `cbor:"Stat,omitempty"`
	SingleMetricAnomalyDetector *singleMetricAnomalyDetectorCBR  `cbor:"SingleMetricAnomalyDetector,omitempty"`
	MetricMathAnomalyDetector   *metricMathAnomalyDetectorCBR    `cbor:"MetricMathAnomalyDetector,omitempty"`
	Configuration               *anomalyDetectorConfigurationCBR `cbor:"Configuration,omitempty"`
	MetricCharacteristics       *metricCharacteristicsCBR        `cbor:"MetricCharacteristics,omitempty"`
}

// describeAnomalyDetectorsInput is the shared DescribeAnomalyDetectors request.
type describeAnomalyDetectorsInput struct {
	Namespace            string         `cbor:"Namespace,omitempty"`
	MetricName           string         `cbor:"MetricName,omitempty"`
	Dimensions           []dimensionCBR `cbor:"Dimensions,omitempty"`
	AnomalyDetectorTypes []string       `cbor:"AnomalyDetectorTypes,omitempty"`
	MaxResults           *int           `cbor:"MaxResults,omitempty"`
	NextToken            string         `cbor:"NextToken,omitempty"`
}

type describeAnomalyDetectorsResult struct {
	Detectors []mondriver.AnomalyDetector
	NextToken string
}

func (h *Handler) anomalyStore() (anomalyDetectorStore, error) {
	store, ok := h.monitoring.(anomalyDetectorStore)
	if !ok {
		return nil, newWireError(errUnknownOperation, "anomaly detectors are not supported")
	}

	return store, nil
}

func (h *Handler) putAnomalyDetectorCore(ctx context.Context, in *anomalyDetectorInput) error {
	store, err := h.anomalyStore()
	if err != nil {
		return err
	}

	d, err := resolveDetector(in)
	if err != nil {
		return err
	}

	applyDetectorConfiguration(&d, in)

	return store.PutAnomalyDetector(ctx, d)
}

func (h *Handler) deleteAnomalyDetectorCore(ctx context.Context, in *anomalyDetectorInput) error {
	store, err := h.anomalyStore()
	if err != nil {
		return err
	}

	d, err := resolveDetector(in)
	if err != nil {
		return err
	}

	if err := store.DeleteAnomalyDetector(ctx, d); err != nil {
		if cerrors.IsNotFound(err) {
			return newNotFoundError(errResourceNotFoundException, errMsgDetectorDoesntExist)
		}

		return err
	}

	return nil
}

func (h *Handler) describeAnomalyDetectorsCore(
	ctx context.Context, in *describeAnomalyDetectorsInput,
) (describeAnomalyDetectorsResult, error) {
	store, err := h.anomalyStore()
	if err != nil {
		return describeAnomalyDetectorsResult{}, err
	}

	types, size, offset, err := describeDetectorParams(in)
	if err != nil {
		return describeAnomalyDetectorsResult{}, err
	}

	all, err := store.DescribeAnomalyDetectors(ctx)
	if err != nil {
		return describeAnomalyDetectorsResult{}, err
	}

	wantDims := toDimensionMap(in.Dimensions)
	matched := make([]mondriver.AnomalyDetector, 0, len(all))

	for i := range all {
		if detectorMatches(&all[i], in, wantDims, types) {
			matched = append(matched, all[i])
		}
	}

	from, to, next := pageWindow(len(matched), offset, size)
	res := describeAnomalyDetectorsResult{Detectors: matched[from:to]}

	if next > 0 {
		res.NextToken = encodeOffsetToken(next)
	}

	return res, nil
}

// describeDetectorParams validates the type list and the paging inputs.
func describeDetectorParams(in *describeAnomalyDetectorsInput) (types map[string]bool, size, offset int, err error) {
	if len(in.AnomalyDetectorTypes) > maxDetectorTypes {
		return nil, 0, 0, newWireError(errInvalidParameterValue, "AnomalyDetectorTypes can have at most 2 members.")
	}

	types = map[string]bool{}

	for _, t := range in.AnomalyDetectorTypes {
		if t != detectorTypeSingle && t != detectorTypeMath {
			return nil, 0, 0, newWireError(errInvalidParameterValue, "The value "+t+
				" for parameter AnomalyDetectorTypes is not valid. Valid values are SINGLE_METRIC and METRIC_MATH.")
		}

		types[t] = true
	}

	if len(types) == 0 {
		types[detectorTypeSingle] = true
	}

	size = maxDetectorPageSize

	if in.MaxResults != nil {
		size = *in.MaxResults
		if size < 1 || size > maxDetectorPageSize {
			return nil, 0, 0, newWireError(errInvalidParameterValue, "The value "+strconv.Itoa(size)+
				" for parameter MaxResults is not valid. It must be between 1 and 100.")
		}
	}

	offset, err = offsetFromToken(in.NextToken, errInvalidNextToken)

	return types, size, offset, err
}

// detectorMatches applies the filters. Namespace, MetricName and Dimensions
// only narrow single-metric detectors. A detector matches a dimension filter
// when it has every filter dimension, maybe among others: the API returns
// all the models "of multiple metrics that have these dimensions".
func detectorMatches(
	d *mondriver.AnomalyDetector, in *describeAnomalyDetectorsInput, wantDims map[string]string, types map[string]bool,
) bool {
	if len(d.Metrics) > 0 {
		return types[detectorTypeMath]
	}

	if !types[detectorTypeSingle] {
		return false
	}

	if !optionalMatch(in.Namespace, d.Namespace) || !optionalMatch(in.MetricName, d.MetricName) {
		return false
	}

	for k, v := range wantDims {
		if have, ok := d.Dimensions[k]; !ok || have != v {
			return false
		}
	}

	return true
}

// resolveDetector reads the detector identity from the one form the request
// uses: the legacy top-level fields, SingleMetricAnomalyDetector or
// MetricMathAnomalyDetector.
func resolveDetector(in *anomalyDetectorInput) (mondriver.AnomalyDetector, error) {
	legacy := in.Namespace != "" || in.MetricName != "" || in.Stat != "" || len(in.Dimensions) > 0

	forms := 0

	for _, set := range []bool{legacy, in.SingleMetricAnomalyDetector != nil, in.MetricMathAnomalyDetector != nil} {
		if set {
			forms++
		}
	}

	switch {
	case forms > 1:
		return mondriver.AnomalyDetector{}, newWireError(errInvalidParameterCombo,
			"Use only one of SingleMetricAnomalyDetector, MetricMathAnomalyDetector, or the Namespace, MetricName, Dimensions and Stat parameters.")
	case forms == 0:
		return mondriver.AnomalyDetector{}, newWireError(errMissingParameter,
			"You must specify either SingleMetricAnomalyDetector or MetricMathAnomalyDetector.")
	case in.MetricMathAnomalyDetector != nil:
		queries := toDriverQueries(in.MetricMathAnomalyDetector.MetricDataQueries)
		if len(queries) == 0 {
			return mondriver.AnomalyDetector{}, newWireError(errMissingParameter, "The parameter MetricDataQueries is required.")
		}

		return mondriver.AnomalyDetector{Metrics: queries}, nil
	}

	single := in.SingleMetricAnomalyDetector
	if single == nil {
		single = &singleMetricAnomalyDetectorCBR{Namespace: in.Namespace, MetricName: in.MetricName, Dimensions: in.Dimensions, Stat: in.Stat}
	}

	return mondriver.AnomalyDetector{
		AccountID: single.AccountID, Namespace: single.Namespace, MetricName: single.MetricName,
		Dimensions: toDimensionMap(single.Dimensions), Stat: single.Stat,
	}, nil
}

// applyDetectorConfiguration copies Configuration and MetricCharacteristics
// onto d. A range member the request left out is the zero time.
func applyDetectorConfiguration(d *mondriver.AnomalyDetector, in *anomalyDetectorInput) {
	if mc := in.MetricCharacteristics; mc != nil {
		d.PeriodicSpikes = mc.PeriodicSpikes
	}

	if in.Configuration == nil {
		return
	}

	d.MetricTimezone = in.Configuration.MetricTimezone

	for _, r := range in.Configuration.ExcludedTimeRanges {
		d.ExcludedTimeRanges = append(d.ExcludedTimeRanges,
			mondriver.TimeRange{StartTime: timeOrZero(r.StartTime).UTC(), EndTime: timeOrZero(r.EndTime).UTC()})
	}
}
