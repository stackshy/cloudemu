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
	mondriver.AnomalyDetectorFinder
	DeleteAnomalyDetector(ctx context.Context, d mondriver.AnomalyDetector) error
}

// Limits from the API reference.
const (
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

	matched, err := store.DescribeAnomalyDetectors(ctx, &mondriver.AnomalyDetectorFilter{
		Types: in.AnomalyDetectorTypes, Namespace: in.Namespace, MetricName: in.MetricName, Dimensions: toDimensionMap(in.Dimensions),
	})
	if err != nil {
		return describeAnomalyDetectorsResult{}, err
	}

	size, offset, err := detectorPage(in)
	if err != nil {
		return describeAnomalyDetectorsResult{}, err
	}

	from, to, next := pageWindow(len(matched), offset, size)
	res := describeAnomalyDetectorsResult{Detectors: matched[from:to]}

	if next > 0 {
		res.NextToken = encodeOffsetToken(next)
	}

	return res, nil
}

func detectorPage(in *describeAnomalyDetectorsInput) (size, offset int, err error) {
	size = maxDetectorPageSize

	if in.MaxResults != nil {
		size = *in.MaxResults
		if size < 1 || size > maxDetectorPageSize {
			return 0, 0, newWireError(errInvalidParameterValue, "The value "+strconv.Itoa(size)+
				" for parameter MaxResults is not valid. It must be between 1 and 100.")
		}
	}

	offset, err = offsetFromToken(in.NextToken, errInvalidNextToken)

	return size, offset, err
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
