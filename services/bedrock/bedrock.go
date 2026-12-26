// Package bedrock provides a portable foundation-model API with cross-cutting
// concerns. It wraps a driver.Bedrock with recording, metrics, rate limiting,
// error injection, and latency simulation.
package bedrock

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/inject"
	"github.com/stackshy/cloudemu/v2/features/metrics"
	"github.com/stackshy/cloudemu/v2/features/ratelimit"
	"github.com/stackshy/cloudemu/v2/features/recorder"
	"github.com/stackshy/cloudemu/v2/services/bedrock/driver"
)

// serviceLabel is the service label of the recorded, metered and injected calls.
const serviceLabel = "bedrock"

// Bedrock is the portable foundation-model type wrapping a driver with
// cross-cutting concerns.
type Bedrock struct {
	driver   driver.Bedrock
	recorder *recorder.Recorder
	metrics  *metrics.Collector
	limiter  *ratelimit.Limiter
	injector *inject.Injector
	latency  time.Duration
}

// NewBedrock creates a new portable Bedrock wrapping the given driver.
func NewBedrock(d driver.Bedrock, opts ...Option) *Bedrock {
	b := &Bedrock{driver: d}
	for _, opt := range opts {
		opt(b)
	}

	return b
}

// Option configures a portable Bedrock.
type Option func(*Bedrock)

// WithRecorder sets the recorder.
func WithRecorder(r *recorder.Recorder) Option { return func(b *Bedrock) { b.recorder = r } }

// WithMetrics sets the metrics collector.
func WithMetrics(m *metrics.Collector) Option { return func(b *Bedrock) { b.metrics = m } }

// WithRateLimiter sets the rate limiter.
func WithRateLimiter(l *ratelimit.Limiter) Option { return func(b *Bedrock) { b.limiter = l } }

// WithErrorInjection sets the error injector.
func WithErrorInjection(i *inject.Injector) Option { return func(b *Bedrock) { b.injector = i } }

// WithLatency sets simulated latency.
func WithLatency(d time.Duration) Option { return func(b *Bedrock) { b.latency = d } }

func (b *Bedrock) do(_ context.Context, op string, input any, fn func() (any, error)) (any, error) {
	start := time.Now()

	if b.injector != nil {
		if err := b.injector.Check(&config.Call{Op: config.Op{Service: serviceLabel, Operation: op, CanFail: true}}); err != nil {
			b.rec(op, input, nil, err, time.Since(start))
			return nil, err
		}
	}

	if b.limiter != nil {
		if err := b.limiter.Allow(); err != nil {
			b.rec(op, input, nil, err, time.Since(start))
			return nil, err
		}
	}

	if b.latency > 0 {
		time.Sleep(b.latency)
	}

	out, err := fn()
	dur := time.Since(start)

	if b.metrics != nil {
		labels := map[string]string{"service": serviceLabel, "operation": op}
		b.metrics.Counter("calls_total", 1, labels)
		b.metrics.Histogram("call_duration", dur, labels)

		if err != nil {
			b.metrics.Counter("errors_total", 1, labels)
		}
	}

	b.rec(op, input, out, err, dur)

	return out, err
}

func (b *Bedrock) rec(op string, input, output any, err error, dur time.Duration) {
	if b.recorder != nil {
		b.recorder.Record(&recorder.Call{
			Service: serviceLabel, Operation: op, Input: input, Output: output, Error: err, Duration: dur,
		})
	}
}

// ListFoundationModels lists the available foundation models.
func (b *Bedrock) ListFoundationModels(ctx context.Context, filter driver.FoundationModelFilter) ([]driver.FoundationModel, error) {
	out, err := b.do(ctx, "ListFoundationModels", filter, func() (any, error) { return b.driver.ListFoundationModels(ctx, filter) })
	if err != nil {
		return nil, err
	}

	return out.([]driver.FoundationModel), nil
}

// GetFoundationModel retrieves a single foundation model by ID.
func (b *Bedrock) GetFoundationModel(ctx context.Context, modelID string) (*driver.FoundationModel, error) {
	out, err := b.do(ctx, "GetFoundationModel", modelID, func() (any, error) { return b.driver.GetFoundationModel(ctx, modelID) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.FoundationModel), nil
}

// CreateModelCustomizationJob starts a model-customization (fine-tuning) job.
//
//nolint:gocritic // cfg matches the driver interface signature; copied once on entry.
func (b *Bedrock) CreateModelCustomizationJob(ctx context.Context, cfg driver.CustomizationJobConfig) (*driver.CustomizationJob, error) {
	out, err := b.do(ctx, "CreateModelCustomizationJob", cfg, func() (any, error) {
		return b.driver.CreateModelCustomizationJob(ctx, cfg)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.CustomizationJob), nil
}

// GetModelCustomizationJob retrieves a customization job by ARN or name.
func (b *Bedrock) GetModelCustomizationJob(ctx context.Context, jobIdentifier string) (*driver.CustomizationJob, error) {
	out, err := b.do(ctx, "GetModelCustomizationJob", jobIdentifier, func() (any, error) {
		return b.driver.GetModelCustomizationJob(ctx, jobIdentifier)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.CustomizationJob), nil
}

// ListModelCustomizationJobs lists all customization jobs.
func (b *Bedrock) ListModelCustomizationJobs(ctx context.Context) ([]driver.CustomizationJob, error) {
	out, err := b.do(ctx, "ListModelCustomizationJobs", nil, func() (any, error) {
		return b.driver.ListModelCustomizationJobs(ctx)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.CustomizationJob), nil
}

// ListCustomModels lists all custom models.
func (b *Bedrock) ListCustomModels(ctx context.Context) ([]driver.CustomModel, error) {
	out, err := b.do(ctx, "ListCustomModels", nil, func() (any, error) { return b.driver.ListCustomModels(ctx) })
	if err != nil {
		return nil, err
	}

	return out.([]driver.CustomModel), nil
}

// GetCustomModel retrieves a custom model by ARN or name.
func (b *Bedrock) GetCustomModel(ctx context.Context, modelIdentifier string) (*driver.CustomModel, error) {
	out, err := b.do(ctx, "GetCustomModel", modelIdentifier, func() (any, error) {
		return b.driver.GetCustomModel(ctx, modelIdentifier)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.CustomModel), nil
}

// DeleteCustomModel deletes a custom model by ARN or name.
func (b *Bedrock) DeleteCustomModel(ctx context.Context, modelIdentifier string) error {
	_, err := b.do(ctx, "DeleteCustomModel", modelIdentifier, func() (any, error) {
		return nil, b.driver.DeleteCustomModel(ctx, modelIdentifier)
	})

	return err
}

// InvokeModel runs (emulated) inference against a model with a native payload.
func (b *Bedrock) InvokeModel(ctx context.Context, in driver.InvokeModelInput) (*driver.InvokeModelResult, error) {
	out, err := b.do(ctx, "InvokeModel", in.ModelID, func() (any, error) { return b.driver.InvokeModel(ctx, in) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.InvokeModelResult), nil
}

// Converse runs (emulated) inference using the structured Converse API.
func (b *Bedrock) Converse(ctx context.Context, in driver.ConverseInput) (*driver.ConverseOutput, error) {
	out, err := b.do(ctx, "Converse", in.ModelID, func() (any, error) { return b.driver.Converse(ctx, in) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.ConverseOutput), nil
}

// CountTokens returns an emulated input-token count for a would-be request.
//
//nolint:gocritic // in matches the driver interface signature; read without mutation.
func (b *Bedrock) CountTokens(ctx context.Context, in driver.CountTokensInput) (int, error) {
	out, err := b.do(ctx, "CountTokens", in.ModelID, func() (any, error) { return b.driver.CountTokens(ctx, in) })
	if err != nil {
		return 0, err
	}

	return out.(int), nil
}

// ApplyGuardrail evaluates content against a guardrail.
func (b *Bedrock) ApplyGuardrail(ctx context.Context, in driver.ApplyGuardrailInput) (*driver.ApplyGuardrailOutput, error) {
	out, err := b.do(ctx, "ApplyGuardrail", in.GuardrailIdentifier, func() (any, error) { return b.driver.ApplyGuardrail(ctx, in) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.ApplyGuardrailOutput), nil
}

// TagResource attaches tags to a Bedrock resource by ARN.
func (b *Bedrock) TagResource(ctx context.Context, resourceARN string, tags []driver.Tag) error {
	_, err := b.do(ctx, "TagResource", resourceARN, func() (any, error) {
		return nil, b.driver.TagResource(ctx, resourceARN, tags)
	})

	return err
}

// UntagResource removes tag keys from a Bedrock resource by ARN.
func (b *Bedrock) UntagResource(ctx context.Context, resourceARN string, tagKeys []string) error {
	_, err := b.do(ctx, "UntagResource", resourceARN, func() (any, error) {
		return nil, b.driver.UntagResource(ctx, resourceARN, tagKeys)
	})

	return err
}

// ListTagsForResource lists the tags attached to a Bedrock resource by ARN.
func (b *Bedrock) ListTagsForResource(ctx context.Context, resourceARN string) ([]driver.Tag, error) {
	out, err := b.do(ctx, "ListTagsForResource", resourceARN, func() (any, error) {
		return b.driver.ListTagsForResource(ctx, resourceARN)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.Tag), nil
}

// CreateGuardrail creates a content guardrail.
//
//nolint:gocritic // cfg matches the driver interface signature; copied once on entry.
func (b *Bedrock) CreateGuardrail(ctx context.Context, cfg driver.GuardrailConfig) (*driver.Guardrail, error) {
	out, err := b.do(ctx, "CreateGuardrail", cfg, func() (any, error) { return b.driver.CreateGuardrail(ctx, cfg) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.Guardrail), nil
}

// GetGuardrail retrieves a guardrail by identifier and optional version.
func (b *Bedrock) GetGuardrail(ctx context.Context, identifier, version string) (*driver.Guardrail, error) {
	out, err := b.do(ctx, "GetGuardrail", identifier, func() (any, error) { return b.driver.GetGuardrail(ctx, identifier, version) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.Guardrail), nil
}

// ListGuardrails lists guardrails, optionally scoped to a single identifier
// (which expands to one entry per version).
func (b *Bedrock) ListGuardrails(ctx context.Context, identifier string) ([]driver.Guardrail, error) {
	out, err := b.do(ctx, "ListGuardrails", identifier, func() (any, error) { return b.driver.ListGuardrails(ctx, identifier) })
	if err != nil {
		return nil, err
	}

	return out.([]driver.Guardrail), nil
}

// UpdateGuardrail updates a guardrail's mutable fields.
//
//nolint:gocritic // cfg matches the driver interface signature; copied once on entry.
func (b *Bedrock) UpdateGuardrail(ctx context.Context, identifier string, cfg driver.GuardrailConfig) (*driver.Guardrail, error) {
	out, err := b.do(ctx, "UpdateGuardrail", identifier, func() (any, error) { return b.driver.UpdateGuardrail(ctx, identifier, cfg) })
	if err != nil {
		return nil, err
	}

	return out.(*driver.Guardrail), nil
}

// CreateGuardrailVersion snapshots a guardrail's DRAFT into a new immutable
// numbered version, returning the guardrail ID and the assigned version.
func (b *Bedrock) CreateGuardrailVersion(
	ctx context.Context, identifier, description string,
) (guardrailID, version string, err error) {
	out, err := b.do(ctx, "CreateGuardrailVersion", identifier, func() (any, error) {
		id, ver, cErr := b.driver.CreateGuardrailVersion(ctx, identifier, description)
		return [2]string{id, ver}, cErr
	})
	if err != nil {
		return "", "", err
	}

	pair := out.([2]string)

	return pair[0], pair[1], nil
}

// DeleteGuardrail deletes a guardrail, or a single version when version is set.
func (b *Bedrock) DeleteGuardrail(ctx context.Context, identifier, version string) error {
	_, err := b.do(ctx, "DeleteGuardrail", identifier, func() (any, error) {
		return nil, b.driver.DeleteGuardrail(ctx, identifier, version)
	})

	return err
}

// CreateProvisionedModelThroughput provisions throughput for a model.
//
//nolint:gocritic // cfg matches the driver interface signature; copied once on entry.
func (b *Bedrock) CreateProvisionedModelThroughput(
	ctx context.Context, cfg driver.ProvisionedThroughputConfig,
) (*driver.ProvisionedThroughput, error) {
	out, err := b.do(ctx, "CreateProvisionedModelThroughput", cfg, func() (any, error) {
		return b.driver.CreateProvisionedModelThroughput(ctx, cfg)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.ProvisionedThroughput), nil
}

// GetProvisionedModelThroughput retrieves provisioned throughput by identifier.
func (b *Bedrock) GetProvisionedModelThroughput(ctx context.Context, identifier string) (*driver.ProvisionedThroughput, error) {
	out, err := b.do(ctx, "GetProvisionedModelThroughput", identifier, func() (any, error) {
		return b.driver.GetProvisionedModelThroughput(ctx, identifier)
	})
	if err != nil {
		return nil, err
	}

	return out.(*driver.ProvisionedThroughput), nil
}

// ListProvisionedModelThroughputs lists all provisioned throughputs.
func (b *Bedrock) ListProvisionedModelThroughputs(ctx context.Context) ([]driver.ProvisionedThroughput, error) {
	out, err := b.do(ctx, "ListProvisionedModelThroughputs", nil, func() (any, error) {
		return b.driver.ListProvisionedModelThroughputs(ctx)
	})
	if err != nil {
		return nil, err
	}

	return out.([]driver.ProvisionedThroughput), nil
}

// DeleteProvisionedModelThroughput deletes provisioned throughput by identifier.
func (b *Bedrock) DeleteProvisionedModelThroughput(ctx context.Context, identifier string) error {
	_, err := b.do(ctx, "DeleteProvisionedModelThroughput", identifier, func() (any, error) {
		return nil, b.driver.DeleteProvisionedModelThroughput(ctx, identifier)
	})

	return err
}

// PutModelInvocationLoggingConfiguration sets the invocation logging config.
func (b *Bedrock) PutModelInvocationLoggingConfiguration(ctx context.Context, cfg driver.LoggingConfig) error {
	_, err := b.do(ctx, "PutModelInvocationLoggingConfiguration", cfg, func() (any, error) {
		return nil, b.driver.PutModelInvocationLoggingConfiguration(ctx, cfg)
	})

	return err
}

// GetModelInvocationLoggingConfiguration returns the invocation logging config.
func (b *Bedrock) GetModelInvocationLoggingConfiguration(ctx context.Context) (*driver.LoggingConfig, error) {
	out, err := b.do(ctx, "GetModelInvocationLoggingConfiguration", nil, func() (any, error) {
		return b.driver.GetModelInvocationLoggingConfiguration(ctx)
	})
	if err != nil {
		return nil, err
	}

	cfg, _ := out.(*driver.LoggingConfig)

	return cfg, nil
}

// DeleteModelInvocationLoggingConfiguration clears the invocation logging config.
func (b *Bedrock) DeleteModelInvocationLoggingConfiguration(ctx context.Context) error {
	_, err := b.do(ctx, "DeleteModelInvocationLoggingConfiguration", nil, func() (any, error) {
		return nil, b.driver.DeleteModelInvocationLoggingConfiguration(ctx)
	})

	return err
}
