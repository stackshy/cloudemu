package driver

import "context"

// The interfaces in this file are OPTIONAL capabilities, discovered by type
// assertion: only AWS CloudWatch has them.

// CompositeAlarms manages alarms that watch other alarms.
type CompositeAlarms interface {
	PutCompositeAlarm(ctx context.Context, cfg CompositeAlarmConfig) error
	DescribeCompositeAlarms(ctx context.Context, names []string) ([]CompositeAlarmInfo, error)
	DeleteCompositeAlarms(ctx context.Context, names []string) error
}

// AlarmBatchDeleter deletes metric and composite alarms in one checked call, so
// nothing is deleted when one of them may not be.
type AlarmBatchDeleter interface {
	DeleteAlarms(ctx context.Context, names []string) error
}

// AlarmQuerier answers DescribeAlarms with every filter applied.
type AlarmQuerier interface {
	QueryAlarms(ctx context.Context, q *AlarmQuery) (*AlarmQueryResult, error)
}

// AlarmActionsToggler turns the actions of alarms on or off.
type AlarmActionsToggler interface {
	SetAlarmActionsEnabled(ctx context.Context, names []string, enabled bool) error
}

// AlarmTagger keeps the tags of an alarm.
type AlarmTagger interface {
	AddAlarmTags(ctx context.Context, alarmName string, tags map[string]string) error
	RemoveAlarmTags(ctx context.Context, alarmName string, keys []string) error
	AlarmTags(ctx context.Context, alarmName string) (map[string]string, error)
}

// AlarmStateDataSetter stores StateReasonData with the new state of an alarm.
type AlarmStateDataSetter interface {
	SetAlarmStateWithData(ctx context.Context, name, state, reason, reasonData string) error
}

// AnomalyDetectors manages anomaly detectors.
type AnomalyDetectors interface {
	PutAnomalyDetector(ctx context.Context, d AnomalyDetector) error
	AnomalyDetectorFinder
	DeleteAnomalyDetector(ctx context.Context, d AnomalyDetector) error
}
