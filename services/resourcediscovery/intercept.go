package resourcediscovery

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
)

// opService is the service name of the engine's calls in the chain.
const opService = "resourcediscovery"

// Names of the arguments an interceptor sees.
const (
	argARN = "arn"
	argKey = "key"
)

// Intercepted returns the engine a caller uses: each of its operations runs
// chain once, whatever services it reads or tags. native is the cloud's name
// of the service in front of it. The drivers of the engine stay the raw
// mocks, so one operation is one call.
func (e *Engine) Intercepted(chain *intercept.Chain, native string) *Engine {
	out := *e
	out.chain, out.native = chain, native

	return &out
}

// Raw returns the engine without the chain, for a reader inside the emulator
// that is no caller operation, such as the cost estimate.
func (e *Engine) Raw() *Engine {
	out := *e
	out.chain = nil

	return &out
}

func (e *Engine) op(name string) config.Op {
	return config.Op{Service: opService, Native: e.native, Operation: name, CanFail: true}
}

// ListAll walks every configured driver and returns the merged inventory.
// Nil drivers are skipped silently. The first walker error short-circuits
// the rest.
func (e *Engine) ListAll(ctx context.Context) ([]Resource, error) {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return intercept.Call1(ctx, e.chain, e.op("ListAll"), func() map[string]any { return nil },
		func(ctx context.Context) ([]Resource, error) { return e.list(ctx, &Query{}) })
}

// List walks every configured driver and returns resources matching q.
//
//nolint:gocritic // q is the public Query filter, taken by value by API contract
func (e *Engine) List(ctx context.Context, q Query) ([]Resource, error) {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return intercept.Call1(ctx, e.chain, e.op("List"), func() map[string]any { return map[string]any{"query": q} },
		func(ctx context.Context) ([]Resource, error) { return e.list(ctx, &q) })
}

// SearchByTag returns every resource carrying tag key. If value is non-empty,
// the tag's value must also match exactly.
func (e *Engine) SearchByTag(ctx context.Context, key, value string) ([]Resource, error) {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return intercept.Call1(ctx, e.chain, e.op("SearchByTag"),
		func() map[string]any { return map[string]any{argKey: key, "value": value} },
		func(ctx context.Context) ([]Resource, error) {
			return e.list(ctx, &Query{Tags: map[string]string{key: value}})
		})
}

// GetTagKeys returns the deduplicated, sorted set of tag keys present on
// any resource across the engine's drivers.
func (e *Engine) GetTagKeys(ctx context.Context) ([]string, error) {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return intercept.Call1(ctx, e.chain, e.op("GetTagKeys"), func() map[string]any { return nil }, e.tagKeys)
}

// GetTagValues returns the deduplicated, sorted set of values seen for the
// given tag key across every resource.
func (e *Engine) GetTagValues(ctx context.Context, key string) ([]string, error) {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return intercept.Call1(ctx, e.chain, e.op("GetTagValues"), func() map[string]any { return map[string]any{argKey: key} },
		func(ctx context.Context) ([]string, error) { return e.tagValues(ctx, key) })
}

// TagResourceByARN merges tags into the resource identified by arn. The arn
// is parsed to determine the underlying service and resource type, then
// dispatched to the matching driver's tag-mutation method. Tagging is
// additive: existing tags are preserved and overlapping keys are overwritten.
//
// Supported AWS resources:
//   - S3 bucket:            arn:aws:s3:::name
//   - DynamoDB table:       arn:aws:dynamodb:region:account:table/name
//   - EC2 compute:          arn:aws:ec2:region:account:{instance,volume,snapshot,image}/id
//   - EC2 networking:       arn:aws:ec2:region:account:{vpc,subnet,security-group}/id
//   - Lambda function:      arn:aws:lambda:region:account:function:name
//   - Secrets Manager:      arn:aws:secretsmanager:region:account:secret:name
//   - SNS topic:            arn:aws:sns:region:account:name
//   - SQS queue:            arn:aws:sqs:region:account:name
//   - ElastiCache:          arn:aws:elasticache:region:account:cluster:name
//   - ECR repository:       arn:aws:ecr:region:account:repository/name
//   - CloudWatch Logs:      arn:aws:logs:region:account:log-group:name
//   - RDS:                  arn:aws:rds:region:account:db:name
//   - IAM role/user:        arn:aws:iam::account:{role,user}/name
//
// Returns InvalidArgument for services/resource types without a tag store
// (e.g. CloudWatch alarms, Route 53 zones, IAM policies/groups) or for
// unparseable ARNs.
func (e *Engine) TagResourceByARN(ctx context.Context, arn string, tags map[string]string) error {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return intercept.CallE(ctx, e.chain, e.op("TagResourceByARN"),
		func() map[string]any { return map[string]any{argARN: arn, "tags": tags} },
		func(ctx context.Context) error { return e.tagByARN(ctx, arn, tags) })
}

// UntagResourceByARN removes the given tag keys from the resource identified
// by arn. ARN parsing rules match TagResourceByARN.
func (e *Engine) UntagResourceByARN(ctx context.Context, arn string, keys []string) error {
	ctx, done := lifecycle.Boundary(ctx)
	defer done()

	return intercept.CallE(ctx, e.chain, e.op("UntagResourceByARN"),
		func() map[string]any { return map[string]any{argARN: arn, "keys": keys} },
		func(ctx context.Context) error { return e.untagByARN(ctx, arn, keys) })
}
