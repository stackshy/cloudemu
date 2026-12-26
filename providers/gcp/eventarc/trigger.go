package eventarc

import (
	"context"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

var _ driver.EventarcTriggers = (*Mock)(nil)

// CreateEventarcTrigger stores a new trigger in one step, so its name is taken
// before the transport is created, and drops it again when that fails.
func (m *Mock) CreateEventarcTrigger(ctx context.Context, cfg *driver.EventarcTriggerConfig) (*driver.Rule, error) {
	if cfg.Rule.Name == "" {
		return nil, errors.New(errors.InvalidArgument, "trigger name is required")
	}

	bd, ok := m.buses.Get(cfg.Rule.EventBus)
	if !ok {
		return nil, errors.Newf(errors.NotFound, "channel %q not found", cfg.Rule.EventBus)
	}

	state := cfg.Rule.State
	if state == "" {
		state = defaultTriggerState
	}

	rd := &ruleData{
		rule: driver.Rule{
			Name:         cfg.Rule.Name,
			EventBus:     cfg.Rule.EventBus,
			Description:  cfg.Rule.Description,
			EventPattern: cfg.Rule.EventPattern,
			State:        state,
			CreatedAt:    m.opts.Clock.Now().UTC().Format(time.RFC3339),
		},
		targets: memstore.New[driver.Target](),
	}

	for _, t := range cfg.Targets {
		rd.targets.Set(t.ID, t)
	}

	rd.rule.Targets = targetsFromStore(rd.targets)

	if !bd.rules.SetIfAbsent(cfg.Rule.Name, rd) {
		return nil, errors.Newf(errors.AlreadyExists, "trigger %q already exists on channel %q", cfg.Rule.Name, cfg.Rule.EventBus)
	}

	if cfg.Transport != nil {
		lifecycle.Defer(ctx, func(ctx context.Context) {
			if cfg.Transport(ctx) != nil {
				removeRule(bd, rd)
			}
		})
	}

	out := rd.rule

	return &out, nil
}

// removeRule removes rd unless another create or an update stored a newer one
// under its name.
func removeRule(bd *busData, rd *ruleData) {
	bd.rules.UpdateOrDelete(rd.rule.Name, func(cur *ruleData) (*ruleData, bool) { return cur, cur != rd })
}
