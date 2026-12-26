// Package monitoring provides a portable monitoring API with cross-cutting concerns.
package monitoring

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/metrics"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// serviceLabel is the service label of the recorded, metered and injected calls.
const serviceLabel = "monitoring"

// Monitoring is the portable monitoring type wrapping a driver.
type Monitoring struct {
	driver   driver.Monitoring
	recorder *recorder.Recorder
	metrics  *metrics.Collector
	limiter  *ratelimit.Limiter
	injector *inject.Injector
	latency  time.Duration
}

func NewMonitoring(d driver.Monitoring, opts ...Option) *Monitoring {
	m := &Monitoring{driver: d}
	for _, opt := range opts {
		opt(m)
	}

	return m
}

type Option func(*Monitoring)

func WithRecorder(r *recorder.Recorder) Option     { return func(m *Monitoring) { m.recorder = r } }
func WithMetrics(mc *metrics.Collector) Option     { return func(m *Monitoring) { m.metrics = mc } }
func WithRateLimiter(l *ratelimit.Limiter) Option  { return func(m *Monitoring) { m.limiter = l } }
func WithErrorInjection(i *inject.Injector) Option { return func(m *Monitoring) { m.injector = i } }
func WithLatency(d time.Duration) Option           { return func(m *Monitoring) { m.latency = d } }

func (m *Monitoring) do(_ context.Context, op string, input any, fn func() (any, error)) (any, error) {
	start := time.Now()

	if m.injector != nil {
		if err := m.injector.Check(&config.Call{Op: config.Op{Service: serviceLabel, Operation: op, CanFail: true}}); err != nil {
			m.rec(op, input, nil, err, time.Since(start))
			return nil, err
		}
	}

	if m.limiter != nil {
		if err := m.limiter.Allow(); err != nil {
			m.rec(op, input, nil, err, time.Since(start))
			return nil, err
		}
	}

	if m.latency > 0 {
		time.Sleep(m.latency)
	}

	out, err := fn()
	dur := time.Since(start)

	if m.metrics != nil {
		labels := map[string]string{"service": serviceLabel, "operation": op}
		m.metrics.Counter("calls_total", 1, labels)
		m.metrics.Histogram("call_duration", dur, labels)

		if err != nil {
			m.metrics.Counter("errors_total", 1, labels)
		}
	}

	m.rec(op, input, out, err, dur)

	return out, err
}

func (m *Monitoring) rec(op string, input, output any, err error, dur time.Duration) {
	if m.recorder != nil {
		m.recorder.Record(&recorder.Call{
			Service: serviceLabel, Operation: op, Input: input, Output: output, Error: err, Duration: dur,
		})
	}
}

func (m *Monitoring) PutMetricData(ctx context.Context, data []driver.MetricDatum) error {
	_, err := m.do(ctx, "PutMetricData", data, func() (any, error) { return nil, m.driver.PutMetricData(ctx, data) })
	return err
}

//nolint:gocritic // input passed by value to match driver.Monitoring interface pattern
func (m *Monitoring) GetMetricData(ctx context.Context, input driver.GetMetricInput) (*driver.MetricDataResult, error) {
	out, err := m.do(ctx, "GetMetricData", input, func() (any, error) { return m.driver.GetMetricData(ctx, input) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.MetricDataResult), nil
}

func (m *Monitoring) ListMetrics(ctx context.Context, namespace string) ([]string, error) {
	out, err := m.do(ctx, "ListMetrics", namespace, func() (any, error) { return m.driver.ListMetrics(ctx, namespace) })
	if err != nil {
		return nil, err
	}

	return out.([]string), nil
}

//nolint:gocritic // config passed by value to match driver.Monitoring interface pattern
func (m *Monitoring) CreateAlarm(ctx context.Context, config driver.AlarmConfig) error {
	_, err := m.do(ctx, "CreateAlarm", config, func() (any, error) { return nil, m.driver.CreateAlarm(ctx, config) })
	return err
}

func (m *Monitoring) DeleteAlarm(ctx context.Context, name string) error {
	_, err := m.do(ctx, "DeleteAlarm", name, func() (any, error) { return nil, m.driver.DeleteAlarm(ctx, name) })
	return err
}

func (m *Monitoring) DescribeAlarms(ctx context.Context, names []string) ([]driver.AlarmInfo, error) {
	out, err := m.do(ctx, "DescribeAlarms", names, func() (any, error) { return m.driver.DescribeAlarms(ctx, names) })
	if err != nil {
		return nil, err
	}

	return out.([]driver.AlarmInfo), nil
}

func (m *Monitoring) SetAlarmState(ctx context.Context, name, state, reason string) error {
	_, err := m.do(ctx, "SetAlarmState", name, func() (any, error) { return nil, m.driver.SetAlarmState(ctx, name, state, reason) })
	return err
}

// CreateNotificationChannel creates a new notification channel.
func (m *Monitoring) CreateNotificationChannel(
	ctx context.Context, cfg driver.NotificationChannelConfig,
) (*driver.NotificationChannelInfo, error) {
	out, err := m.do(ctx, "CreateNotificationChannel", cfg, func() (any, error) {
		return m.driver.CreateNotificationChannel(ctx, cfg)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.NotificationChannelInfo), nil
}

// DeleteNotificationChannel deletes a notification channel by ID.
func (m *Monitoring) DeleteNotificationChannel(ctx context.Context, id string) error {
	_, err := m.do(ctx, "DeleteNotificationChannel", id, func() (any, error) {
		return nil, m.driver.DeleteNotificationChannel(ctx, id)
	})

	return err
}

// GetNotificationChannel returns a notification channel by ID.
func (m *Monitoring) GetNotificationChannel(ctx context.Context, id string) (*driver.NotificationChannelInfo, error) {
	out, err := m.do(ctx, "GetNotificationChannel", id, func() (any, error) {
		return m.driver.GetNotificationChannel(ctx, id)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.NotificationChannelInfo), nil
}

// ListNotificationChannels returns all notification channels.
func (m *Monitoring) ListNotificationChannels(ctx context.Context) ([]driver.NotificationChannelInfo, error) {
	out, err := m.do(ctx, "ListNotificationChannels", nil, func() (any, error) {
		return m.driver.ListNotificationChannels(ctx)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.NotificationChannelInfo), nil
}

// GetAlarmHistory returns alarm history entries filtered by alarm name.
func (m *Monitoring) GetAlarmHistory(ctx context.Context, alarmName string, limit int) ([]driver.AlarmHistoryEntry, error) {
	out, err := m.do(ctx, "GetAlarmHistory", alarmName, func() (any, error) {
		return m.driver.GetAlarmHistory(ctx, alarmName, limit)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.AlarmHistoryEntry), nil
}
