package driver

import "context"

// OCIRetentionRules keep the objects of a bucket from being changed.
type OCIRetentionRules interface {
	CreateRetentionRule(ctx context.Context, bucket string, spec OCIRetentionRuleSpec) (*OCIRetentionRule, error)
	GetRetentionRule(ctx context.Context, bucket, ruleID string) (*OCIRetentionRule, error)
	ListRetentionRules(ctx context.Context, bucket string) ([]OCIRetentionRule, error)
	UpdateRetentionRule(
		ctx context.Context, bucket, ruleID string, spec OCIRetentionRuleSpec,
	) (*OCIRetentionRule, error)
	DeleteRetentionRule(ctx context.Context, bucket, ruleID string) error
}
