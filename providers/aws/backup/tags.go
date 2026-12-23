package backup

import (
	"context"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/backup/driver"
)

// tagTarget reads and writes the tags of one stored resource.
type tagTarget struct {
	get func() map[string]string
	set func(map[string]string)
}

// tagsIn finds the value keep accepts in a store and returns access to its tags.
func tagsIn[T any](s *memstore.Store[T], keep func(*T) bool, tags func(*T) *map[string]string) (tagTarget, bool) {
	for _, key := range s.Keys() {
		v, ok := s.Get(key)
		if !ok || !keep(&v) {
			continue
		}

		return tagTarget{
			get: func() map[string]string { return *tags(&v) },
			set: func(next map[string]string) {
				s.Update(key, func(cur T) T {
					*tags(&cur) = next

					return cur
				})
			},
		}, true
	}

	return tagTarget{}, false
}

// resolveTaggable finds the resource a tag operation's ARN names. Recovery
// points of types AWS Backup does not fully manage have the ARN of the native
// snapshot, so those are looked up before the ARN is taken apart.
func (m *Mock) resolveTaggable(arn string) (tagTarget, error) {
	target, ok := tagsIn(m.points, func(r *pointRecord) bool { return r.Point.RecoveryPointArn == arn },
		func(r *pointRecord) *map[string]string { return &r.Point.Tags })
	if ok {
		return target, nil
	}

	kind, _ := resourceRefFromARN(arn)

	switch kind {
	case kindVault:
		target, ok = tagsIn(m.vaults, func(v *driver.Vault) bool { return v.Arn == arn },
			func(v *driver.Vault) *map[string]string { return &v.Tags })
	case kindPlan:
		target, ok = tagsIn(m.plans, func(p *driver.Plan) bool { return p.BackupPlanArn == arn },
			func(p *driver.Plan) *map[string]string { return &p.Tags })
	case kindLegalHold:
		target, ok = tagsIn(m.holds, func(h *driver.LegalHold) bool { return h.Arn == arn },
			func(h *driver.LegalHold) *map[string]string { return &h.Tags })
	case kindFramework:
		target, ok = tagsIn(m.frameworks, func(f *driver.Framework) bool { return f.Arn == arn },
			func(f *driver.Framework) *map[string]string { return &f.Tags })
	case kindReportPlan:
		target, ok = tagsIn(m.reportPlans, func(p *driver.ReportPlan) bool { return p.Arn == arn },
			func(p *driver.ReportPlan) *map[string]string { return &p.Tags })
	case kindRestoreTestPlan:
		target, ok = tagsIn(m.testPlans, func(p *driver.RestoreTestingPlan) bool { return p.Arn == arn },
			func(p *driver.RestoreTestingPlan) *map[string]string { return &p.Tags })
	default:
		// A native snapshot ARN that no vault holds is a missing recovery point.
		if _, isARN := parseARN(arn); !isARN {
			return tagTarget{}, invalidParam("invalid AWS Backup resource ARN: %s", arn)
		}
	}

	if !ok {
		return tagTarget{}, notFound("Resource %s not found", arn)
	}

	return target, nil
}

// TagResource merges tags onto a resource.
func (m *Mock) TagResource(_ context.Context, resourceArn string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	target, err := m.resolveTaggable(resourceArn)
	if err != nil {
		return err
	}

	target.set(mergeTags(target.get(), tags))

	return nil
}

// UntagResource removes the given tag keys from a resource.
func (m *Mock) UntagResource(_ context.Context, resourceArn string, tagKeys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	target, err := m.resolveTaggable(resourceArn)
	if err != nil {
		return err
	}

	next := copyTags(target.get())
	for _, k := range tagKeys {
		delete(next, k)
	}

	target.set(next)

	return nil
}

// ListTags returns one page of the tags of a resource. Keys are ordered so
// a NextToken always resumes where the previous page stopped. A zero MaxResults
// means the caller sent none.
func (m *Mock) ListTags(_ context.Context, resourceArn string, page driver.Page) (tags map[string]string, nextToken string, err error) {
	err = checkPage(page)
	if err != nil {
		return nil, "", err
	}

	target, err := m.resolveTaggable(resourceArn)
	if err != nil {
		return nil, "", err
	}

	stored := target.get()

	keys := make([]string, 0, len(stored))
	for k := range stored {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	start, end, nextToken, err := paginate(len(keys), page)
	if err != nil {
		return nil, "", err
	}

	if start == end {
		return nil, nextToken, nil
	}

	tags = make(map[string]string, end-start)
	for _, k := range keys[start:end] {
		tags[k] = stored[k]
	}

	return tags, nextToken, nil
}
