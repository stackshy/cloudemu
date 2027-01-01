package driver

import "time"

// MissingDataAction is what an anomaly detector does when samples are missing.
// Exactly one member is set.
type MissingDataAction struct {
	MarkAsAnomaly *bool
	Skip          *bool
}

// IgnoreNearExpected suppresses anomalies close to the expected value, by an
// absolute amount or by a ratio. Exactly one member is set.
type IgnoreNearExpected struct {
	Amount *float64
	Ratio  *float64
}

// RandomCutForest is the Random Cut Forest configuration of an anomaly detector.
type RandomCutForest struct {
	Query                       string
	ShingleSize                 *int32
	SampleSize                  *int32
	IgnoreNearExpectedFromAbove *IgnoreNearExpected
	IgnoreNearExpectedFromBelow *IgnoreNearExpected
}

// AnomalyDetector is an anomaly detector under a workspace. The emulator stores
// its configuration but does not train or evaluate it.
type AnomalyDetector struct {
	DetectorID                  string
	Arn                         string
	Alias                       string
	EvaluationIntervalInSeconds int32
	MissingDataAction           *MissingDataAction
	Configuration               RandomCutForest
	Labels                      map[string]string
	Status                      string
	CreatedAt                   time.Time
	ModifiedAt                  time.Time
	Tags                        map[string]string

	// Updated reports that the last write changed the resource and did not create
	// it. Two writes can have the same time, so the times do not tell.
	Updated bool
}

// AnomalyDetectorSettings are the settings shared by create and put. A nil
// EvaluationIntervalInSeconds takes the default.
type AnomalyDetectorSettings struct {
	EvaluationIntervalInSeconds *int32
	MissingDataAction           *MissingDataAction
	Configuration               *RandomCutForest
	Labels                      map[string]string
}

// CreateAnomalyDetectorInput is the input to CreateAnomalyDetector.
type CreateAnomalyDetectorInput struct {
	AnomalyDetectorSettings

	WorkspaceID string
	Alias       string
	ClientToken string
	Tags        map[string]string
}

// PutAnomalyDetectorInput is the input to PutAnomalyDetector. It replaces every
// setting of the detector.
type PutAnomalyDetectorInput struct {
	AnomalyDetectorSettings

	WorkspaceID string
	DetectorID  string
}
