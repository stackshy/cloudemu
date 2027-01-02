package configservice

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// PutConfigurationRecorder creates or updates the account's configuration
// recorder. Config allows exactly one customer-managed recorder per account, so
// a Put naming a different recorder while one already exists is a
// MaxNumberOfConfigurationRecordersExceededException. A Put naming the existing
// recorder is an idempotent upsert (real Config's semantics).
//
//nolint:gocritic // rec is the driver ConfigurationRecorder input, taken by value to match the driver API.
func (m *Mock) PutConfigurationRecorder(ctx context.Context, rec driver.ConfigurationRecorder) error {
	if rec.Name == "" {
		rec.Name = defaultName
	}

	if rec.RoleARN == "" {
		return invalidParameter("RoleARN is required")
	}

	if err := validateRecordingMode(rec.RecordingMode); err != nil {
		return err
	}

	if err := validateRecordingGroup(rec.RecordingGroup); err != nil {
		return err
	}

	rec = copyRecorder(&rec)
	withRecordingDefaults(&rec)

	// Changes made so far belong to the group that was in force.
	m.syncResources(ctx)

	if err := m.storeRecorder(&rec); err != nil {
		return err
	}

	m.recordingGroupChanged(ctx)

	return nil
}

// storeRecorder creates the recorder or updates the existing one of that name.
func (m *Mock) storeRecorder(rec *driver.ConfigurationRecorder) error {
	now := m.now()

	// Hold createMu across the scan+insert: the single-recorder cap is not atomic
	// with a per-key SetIfAbsent alone (two DIFFERENT names would each pass the
	// scan and both insert). See Mock.createMu.
	m.createMu.Lock()
	defer m.createMu.Unlock()

	// Guard the single-recorder invariant: if a different recorder exists, reject.
	for _, k := range m.recorders.Keys() {
		if k != rec.Name {
			return maxRecordersExceeded()
		}
	}

	if existing, ok := m.recorders.Get(rec.Name); ok {
		_ = m.editRecorder(existing, func(cur *recorderData) error {
			cur.rec.RoleARN = rec.RoleARN
			cur.rec.RecordingGroup = rec.RecordingGroup
			cur.rec.RecordingMode = rec.RecordingMode
			cur.rec.Tags = copyTags(rec.Tags)

			return nil
		})

		return nil
	}

	rec.Arn = m.arn("config-recorder/" + rec.Name)
	rec.Tags = copyTags(rec.Tags)
	rec.LastStatus = driver.RecorderStatusPending
	rec.LastStatusChangeTime = now
	rec.Recording = false

	m.recorders.Set(rec.Name, &recorderData{rec: *rec})

	return nil
}

func copyRecorder(r *driver.ConfigurationRecorder) driver.ConfigurationRecorder {
	out := *r
	out.Tags = copyTags(r.Tags)

	if r.RecordingGroup != nil {
		rg := *r.RecordingGroup
		rg.ResourceTypes = copyStrings(r.RecordingGroup.ResourceTypes)
		rg.ExclusionByResources = copyStrings(r.RecordingGroup.ExclusionByResources)
		out.RecordingGroup = &rg
	}

	if r.RecordingMode != nil {
		out.RecordingMode = copyRecordingMode(r.RecordingMode)
	}

	return out
}

func copyRecordingMode(rm *driver.RecordingMode) *driver.RecordingMode {
	out := *rm

	if rm.RecordingModeOverrides != nil {
		overrides := make([]driver.RecordingModeOverride, len(rm.RecordingModeOverrides))

		for i := range rm.RecordingModeOverrides {
			ov := rm.RecordingModeOverrides[i]
			ov.ResourceTypes = copyStrings(rm.RecordingModeOverrides[i].ResourceTypes)
			overrides[i] = ov
		}

		out.RecordingModeOverrides = overrides
	}

	return &out
}

// validateRecordingMode rejects a recording frequency outside CONTINUOUS/DAILY.
// An absent frequency is allowed (the field is optional).
func validateRecordingMode(rm *driver.RecordingMode) error {
	if rm == nil {
		return nil
	}

	if err := validateRecordingFrequency(rm.RecordingFrequency); err != nil {
		return err
	}

	for i := range rm.RecordingModeOverrides {
		if err := validateRecordingFrequency(rm.RecordingModeOverrides[i].RecordingFrequency); err != nil {
			return err
		}
	}

	return nil
}

func validateRecordingFrequency(f string) error {
	switch f {
	case "", driver.RecordingFrequencyContinuous, driver.RecordingFrequencyDaily:
		return nil
	default:
		return invalidParameter("RecordingFrequency %q is invalid", f)
	}
}

func (m *Mock) allRecorders() []driver.ConfigurationRecorder {
	keys := sortedKeys(m.recorders.Keys())
	out := make([]driver.ConfigurationRecorder, 0, len(keys))

	for _, k := range keys {
		rd, ok := m.recorders.Get(k)
		if !ok {
			continue
		}

		out = append(out, copyRecorder(&rd.rec))
	}

	return out
}

// DescribeConfigurationRecorders returns the named recorders (all if names is
// empty). A named-but-absent recorder is a NoSuchConfigurationRecorderException.
func (m *Mock) DescribeConfigurationRecorders(
	_ context.Context, names []string,
) ([]driver.ConfigurationRecorder, error) {
	for _, n := range names {
		if !m.recorders.Has(n) {
			return nil, noSuchRecorder(n)
		}
	}

	all := m.allRecorders()

	return filterByNames(all, func(r driver.ConfigurationRecorder) string { return r.Name }, names), nil
}

// DescribeConfigurationRecorderStatus returns the runtime status of the named
// recorders (all if empty).
func (m *Mock) DescribeConfigurationRecorderStatus(
	_ context.Context, names []string,
) ([]driver.ConfigurationRecorder, error) {
	for _, n := range names {
		if !m.recorders.Has(n) {
			return nil, noSuchRecorder(n)
		}
	}

	all := m.allRecorders()

	return filterByNames(all, func(r driver.ConfigurationRecorder) string { return r.Name }, names), nil
}

// ListConfigurationRecorders paginates recorders.
func (m *Mock) ListConfigurationRecorders(
	_ context.Context, page driver.Page,
) ([]driver.ConfigurationRecorder, string, error) {
	return paginate(m.allRecorders(), page)
}

// DeleteConfigurationRecorder removes a recorder, holding the write lock across
// the existence check and delete.
func (m *Mock) DeleteConfigurationRecorder(_ context.Context, name string) error {
	if !m.recorders.Delete(name) {
		return noSuchRecorder(name)
	}

	return nil
}

// StartConfigurationRecorder starts recording. Real Config requires a delivery
// channel before recording can start; without one it is a
// NoAvailableDeliveryChannelException.
//
// Starting records the resources that already exist.
func (m *Mock) StartConfigurationRecorder(ctx context.Context, name string) error {
	rd, ok := m.recorders.Get(name)
	if !ok {
		return noSuchRecorder(name)
	}

	if m.channels.Len() == 0 {
		return noAvailableDeliveryChannel()
	}

	now := m.now()

	_ = m.editRecorder(rd, func(cur *recorderData) error {
		cur.rec.Recording = true
		cur.rec.LastStatus = driver.RecorderStatusSuccess
		cur.rec.LastStartTime = now
		cur.rec.LastStatusChangeTime = now

		return nil
	})

	m.syncResources(ctx)
	m.evaluateRules(ctx, nil, false)

	return nil
}

// StopConfigurationRecorder stops recording. Changes made before the stop are
// recorded first; later ones are not seen until recording starts again.
func (m *Mock) StopConfigurationRecorder(ctx context.Context, name string) error {
	rd, ok := m.recorders.Get(name)
	if !ok {
		return noSuchRecorder(name)
	}

	m.syncResources(ctx)

	now := m.now()

	_ = m.editRecorder(rd, func(cur *recorderData) error {
		cur.rec.Recording = false
		cur.rec.LastStopTime = now
		cur.rec.LastStatusChangeTime = now

		return nil
	})

	return nil
}

// recorderByArn resolves a recorder by its ARN for resource-type association.
func (m *Mock) recorderByArn(arn string) (*recorderData, error) {
	for _, k := range m.recorders.Keys() {
		rd, ok := m.recorders.Get(k)
		if !ok {
			continue
		}

		match := rd.rec.Arn == arn

		if match {
			return rd, nil
		}
	}

	return nil, validation("no configuration recorder with ARN %q", arn)
}

// AssociateResourceTypes makes a recorder record more resource types. It needs an
// inclusion or exclusion strategy: one that records every type has no list to
// change.
func (m *Mock) AssociateResourceTypes(
	ctx context.Context, recorderArn string, resourceTypes []string,
) (driver.ConfigurationRecorder, error) {
	return m.changeResourceTypes(ctx, recorderArn, resourceTypes, true)
}

// DisassociateResourceTypes makes a recorder stop recording resource types.
func (m *Mock) DisassociateResourceTypes(
	ctx context.Context, recorderArn string, resourceTypes []string,
) (driver.ConfigurationRecorder, error) {
	return m.changeResourceTypes(ctx, recorderArn, resourceTypes, false)
}

func (m *Mock) changeResourceTypes(
	ctx context.Context, recorderArn string, types []string, record bool,
) (driver.ConfigurationRecorder, error) {
	if len(types) == 0 {
		return driver.ConfigurationRecorder{}, invalidParameter("ResourceTypes must not be empty")
	}

	rd, err := m.recorderByArn(recorderArn)
	if err != nil {
		return driver.ConfigurationRecorder{}, err
	}

	m.syncResources(ctx)

	var out driver.ConfigurationRecorder

	err = m.editRecorder(rd, func(cur *recorderData) error {
		group, groupErr := withResourceTypes(cur.rec.RecordingGroup, types, record)
		if groupErr != nil {
			return groupErr
		}

		cur.rec.RecordingGroup = group
		out = copyRecorder(&cur.rec)

		return nil
	})
	if err != nil {
		return driver.ConfigurationRecorder{}, err
	}

	m.recordingGroupChanged(ctx)

	return out, nil
}

// withResourceTypes returns a new group that records the given types, or no
// longer does. Under the exclusion strategy that edits the exclusion list the
// other way round.
func withResourceTypes(g *driver.RecordingGroup, types []string, record bool) (*driver.RecordingGroup, error) {
	if g == nil {
		g = &driver.RecordingGroup{RecordingStrategy: strategyInclusion}
	}

	out := &driver.RecordingGroup{
		RecordingStrategy: g.RecordingStrategy, IncludeGlobalResourceTypes: g.IncludeGlobalResourceTypes,
	}

	switch g.RecordingStrategy {
	case strategyInclusion:
		out.ResourceTypes = editTypes(g.ResourceTypes, types, record)
	case strategyExclusion:
		out.ExclusionByResources = editTypes(g.ExclusionByResources, types, !record)
	default:
		return nil, validation("the recording strategy %s does not allow resource types to be associated or disassociated",
			g.RecordingStrategy)
	}

	return out, nil
}

// editTypes returns a sorted copy of list with types added or removed.
func editTypes(list, types []string, add bool) []string {
	set := map[string]bool{}
	for _, t := range list {
		set[t] = true
	}

	for _, t := range types {
		if add {
			set[t] = true
		} else {
			delete(set, t)
		}
	}

	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}

	return sortedKeys(out)
}

// PutServiceLinkedConfigurationRecorder creates a service-linked recorder,
// subject to the same single-recorder invariant.
func (m *Mock) PutServiceLinkedConfigurationRecorder(
	_ context.Context, principal string, tags map[string]string,
) (arn, name string, err error) {
	if principal == "" {
		return "", "", invalidParameter("ServicePrincipal is required")
	}

	name = serviceLinkedPrefix + serviceShortName(principal)

	// Shares the recorders store with PutConfigurationRecorder, so it must hold
	// the same createMu across scan+insert to preserve the single-recorder cap.
	m.createMu.Lock()
	defer m.createMu.Unlock()

	if m.recorders.Len() > 0 && !m.recorders.Has(name) {
		return "", "", maxRecordersExceeded()
	}

	if existing, ok := m.recorders.Get(name); ok {
		arn = existing.rec.Arn

		return arn, name, nil
	}

	now := m.now()
	rec := driver.ConfigurationRecorder{
		Arn:                  m.arn("config-recorder/" + name),
		Name:                 name,
		Tags:                 copyTags(tags),
		LastStatus:           driver.RecorderStatusPending,
		LastStatusChangeTime: now,
	}
	m.recorders.Set(name, &recorderData{rec: rec})

	return rec.Arn, name, nil
}

// PutThirdPartyServiceLinkedConfigurationRecorder is the third-party variant of
// the service-linked recorder create.
func (m *Mock) PutThirdPartyServiceLinkedConfigurationRecorder(
	ctx context.Context, principal string, tags map[string]string,
) (arn, name string, err error) {
	return m.PutServiceLinkedConfigurationRecorder(ctx, principal, tags)
}

// DeleteServiceLinkedConfigurationRecorder deletes a service-linked recorder,
// returning its ARN and name.
func (m *Mock) DeleteServiceLinkedConfigurationRecorder(
	_ context.Context, name string,
) (arn, delName string, err error) {
	rd, ok := m.recorders.Get(name)
	if !ok {
		return "", "", noSuchRecorder(name)
	}

	arn = rd.rec.Arn

	m.recorders.Delete(name)

	return arn, name, nil
}

func serviceShortName(principal string) string {
	// e.g. "securityhub.amazonaws.com" -> "SecurityHub".
	base := principal
	if i := strings.IndexByte(principal, '.'); i > 0 {
		base = principal[:i]
	}

	return strings.ToUpper(base[:1]) + base[1:]
}
