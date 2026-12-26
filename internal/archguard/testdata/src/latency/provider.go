// archguard:path providers/aws/sqs/wait.go
package sqs

import (
	"context"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept"
)

type Mock struct{ opts *config.Options }

func (m *Mock) Send(ctx context.Context) error {
	d := m.opts.Latency // want

	_, err := intercept.Delay(ctx, m.opts.Clock, d) // want

	return err
}

func (m *Mock) Marked(ctx context.Context) bool { return intercept.Delayed(ctx) }
