package bedrock

import (
	"context"
	"strconv"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/bedrock/driver"
)

// guardrailRecord holds a guardrail's mutable working copy (the "DRAFT"
// version) alongside its immutable, numbered version snapshots. Records are
// stored in m.guardrails keyed by the guardrail name. A stored record is
// never edited in place: writers go through editGuardrail, which edits a
// clone under the store's lock.
type guardrailRecord struct {
	draft    *driver.Guardrail
	versions []*driver.Guardrail // numbered snapshots ("1", "2", ...) in creation order
	nextVer  int                 // monotonic next version number; never reused after delete
}

// version returns the snapshot for the given numbered version, or nil.
func (rec *guardrailRecord) version(v string) *driver.Guardrail {
	for _, g := range rec.versions {
		if g.Version == v {
			return g
		}
	}

	return nil
}

// draftSnapshot returns a deep, aliasing-free copy of the DRAFT working copy.
func (rec *guardrailRecord) draftSnapshot() driver.Guardrail {
	return cloneGuardrail(rec.draft)
}

// versionSnapshot returns a deep copy of the given numbered version and true,
// or the zero value and false if no such version exists.
func (rec *guardrailRecord) versionSnapshot(v string) (driver.Guardrail, bool) {
	g := rec.version(v)
	if g == nil {
		return driver.Guardrail{}, false
	}

	return cloneGuardrail(g), true
}

// allSnapshots returns deep copies of the DRAFT plus every numbered version.
func (rec *guardrailRecord) allSnapshots() []driver.Guardrail {
	out := make([]driver.Guardrail, 0, len(rec.versions)+1)
	out = append(out, cloneGuardrail(rec.draft))

	for _, v := range rec.versions {
		out = append(out, cloneGuardrail(v))
	}

	return out
}

// cloneGuardrail returns a value copy of g with its policy object graph
// deep-copied, so the result shares no mutable state with the stored record.
func cloneGuardrail(g *driver.Guardrail) driver.Guardrail {
	result := *g
	result.GuardrailPolicies = deepCopyGuardrailPolicies(g.GuardrailPolicies)

	return result
}

// CreateGuardrailVersion snapshots the current DRAFT into a new immutable,
// numbered version and returns the guardrail ID and the assigned version.
func (m *Mock) CreateGuardrailVersion(
	_ context.Context, identifier, description string,
) (guardrailID, version string, err error) {
	err = m.editGuardrail(identifier, func(rec *guardrailRecord) error {
		version = strconv.Itoa(rec.nextVer)
		rec.nextVer++

		// Deep-copy the draft so the snapshot is independent of later draft
		// edits.
		snapshot := cloneGuardrail(rec.draft)
		snapshot.Version = version

		if description != "" {
			snapshot.Description = description
		}

		now := m.now()
		snapshot.CreatedAt = now
		snapshot.UpdatedAt = now

		rec.versions = append(rec.versions, &snapshot)
		guardrailID = snapshot.ID

		return nil
	})
	if err != nil {
		return "", "", err
	}

	return guardrailID, version, nil
}

// editGuardrail runs fn on a clone of the guardrail named or identified by
// identifier, under the store's lock; the clone replaces the stored record
// when fn succeeds.
func (m *Mock) editGuardrail(identifier string, fn func(*guardrailRecord) error) error {
	rec := m.findGuardrailRecord(identifier)
	if rec == nil {
		return errors.Newf(errors.NotFound, "guardrail %q not found", identifier)
	}

	found, err := m.guardrails.Mutate(rec.draft.Name, func(p **guardrailRecord) error { return fn(*p) })
	if !found {
		return errors.Newf(errors.NotFound, "guardrail %q not found", identifier)
	}

	return err
}
