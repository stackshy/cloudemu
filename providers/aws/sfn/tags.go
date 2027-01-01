package sfn

import (
	"context"

	"github.com/stackshy/cloudemu/v2/services/sfn/driver"
)

// tagEdit returns the tags that replace cur.
type tagEdit func(cur map[string]string) (map[string]string, error)

// tagTarget abstracts the tag map access shared by state machines and
// activities so the tag operations don't branch on resource kind.
type tagTarget struct {
	// get returns the tags of the resource as resolved.
	get func() map[string]string
	// edit stores the tags fn returns for the current resource.
	edit func(fn tagEdit) error
}

// resolveTagTarget locates the taggable resource behind an ARN. Step Functions
// tags apply to state machines and activities.
func (m *Mock) resolveTagTarget(arn string) (tagTarget, error) {
	if validStateMachineARN(arn) {
		sd, ok := m.machines.Get(arn)
		if !ok {
			return tagTarget{}, resourceNotFound(arn)
		}

		return tagTarget{
			get: func() map[string]string { return sd.sm.Tags },
			edit: func(fn tagEdit) error {
				return m.editSM(arn, func(sm *driver.StateMachine) error {
					tags, err := fn(sm.Tags)
					sm.Tags = tags

					return err
				})
			},
		}, nil
	}

	if validActivityARN(arn) {
		ad, ok := m.activities.Get(arn)
		if !ok {
			return tagTarget{}, resourceNotFound(arn)
		}

		return tagTarget{
			get: func() map[string]string { return ad.act.Tags },
			edit: func(fn tagEdit) error {
				found, err := m.activities.Mutate(arn, func(p **actData) error {
					tags, ferr := fn((*p).act.Tags)
					(*p).act.Tags = tags

					return ferr
				})
				if !found {
					return resourceNotFound(arn)
				}

				return err
			},
		}, nil
	}

	return tagTarget{}, invalidArn("%q is not a valid taggable Step Functions ARN", arn)
}

func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	target, err := m.resolveTagTarget(arn)
	if err != nil {
		return err
	}

	return target.edit(func(cur map[string]string) (map[string]string, error) {
		merged := copyTags(cur)
		if merged == nil {
			merged = make(map[string]string, len(tags))
		}

		for k, v := range tags {
			merged[k] = v
		}

		if len(merged) > maxTags {
			return nil, tooManyTags("resource %q would exceed the %d-tag limit", arn, maxTags)
		}

		return merged, nil
	})
}

func (m *Mock) UntagResource(_ context.Context, arn string, tagKeys []string) error {
	target, err := m.resolveTagTarget(arn)
	if err != nil {
		return err
	}

	return target.edit(func(cur map[string]string) (map[string]string, error) {
		current := copyTags(cur)
		for _, k := range tagKeys {
			delete(current, k)
		}

		return current, nil
	})
}

func (m *Mock) ListTagsForResource(_ context.Context, arn string) (map[string]string, error) {
	target, err := m.resolveTagTarget(arn)
	if err != nil {
		return nil, err
	}

	return copyTags(target.get()), nil
}
