package certificatemanager

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/gcperr"
	cmdriver "github.com/stackshy/cloudemu/v2/services/certificatemanager/driver"
)

const (
	entriesSeg         = "certificateMapEntries"
	maxEntryCerts      = 4
	certNameParts6     = 6
	servingStateActive = `"ACTIVE"`
	matcherPrimary     = "PRIMARY"
)

// entryIDPattern is the RFC 1035 label Certificate Manager requires for a
// certificate map entry id.
var entryIDPattern = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)

// entryColl is the collection path of a map's entries, relative to the location.
func entryColl(mapID string) string {
	return certificateMapsColl + "/" + mapID + "/" + entriesSeg
}

// certNameParts parses projects/{p}/locations/{l}/certificates/{id}.
func certNameParts(name string) (project, location, id string, ok bool) {
	p := strings.Split(name, "/")
	if len(p) != certNameParts6 || p[0] != "projects" || p[2] != "locations" || p[4] != certificatesColl {
		return "", "", "", false
	}

	if p[1] == "" || p[3] == "" || p[5] == "" {
		return "", "", "", false
	}

	return p[1], p[3], p[5], true
}

func rawString(fields map[string]json.RawMessage, key string) string {
	var s string
	if raw, ok := fields[key]; ok {
		_ = json.Unmarshal(raw, &s)
	}

	return s
}

// entryCertificates decodes the certificates reference list.
func entryCertificates(fields map[string]json.RawMessage) ([]string, error) {
	raw, ok := fields["certificates"]
	if !ok || !isSet(raw) {
		return nil, nil
	}

	var certs []string
	if err := json.Unmarshal(raw, &certs); err != nil {
		return nil, cerrors.New(cerrors.InvalidArgument, "certificates must be a list of certificate resource names")
	}

	return certs, nil
}

// validateEntryCertificates checks the references of an entry: 1 to 4 well
// formed certificate names that exist. The caller holds a lock.
func (m *Mock) validateEntryCertificates(certs []string) error {
	if len(certs) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "certificates must contain at least one certificate")
	}

	if len(certs) > maxEntryCerts {
		return cerrors.Newf(cerrors.InvalidArgument, "certificates may contain at most %d certificates", maxEntryCerts)
	}

	for _, c := range certs {
		p, l, id, ok := certNameParts(c)
		if !ok {
			return cerrors.Newf(cerrors.InvalidArgument, "invalid certificate name %q, expected projects/*/locations/*/certificates/*", c)
		}

		if !m.certificates.Has(resourceName(certificatesColl, p, l, id)) {
			return cerrors.Newf(cerrors.NotFound, "certificate %q not found", c)
		}
	}

	return nil
}

// validateEntryMatch enforces the hostname / matcher oneof.
func validateEntryMatch(fields map[string]json.RawMessage) error {
	host := rawString(fields, "hostname")
	matcher := rawString(fields, "matcher")

	switch {
	case host != "" && matcher != "":
		return cerrors.New(cerrors.InvalidArgument, "exactly one of hostname or matcher must be set, not both")
	case host == "" && matcher == "":
		return cerrors.New(cerrors.InvalidArgument, "one of hostname or matcher must be set")
	case matcher != "" && matcher != matcherPrimary:
		return cerrors.Newf(cerrors.InvalidArgument, "unsupported matcher %q, expected %s", matcher, matcherPrimary)
	}

	return nil
}

// duplicateMatch reports an existing entry of the map with the same hostname or
// matcher. The caller holds a lock.
func (m *Mock) duplicateMatch(project, location, mapID string, fields map[string]json.RawMessage) bool {
	host, matcher := rawString(fields, "hostname"), rawString(fields, "matcher")

	for _, e := range m.entries.SortedValues() {
		if e.Project != project || e.Location != location || e.Parent != mapID {
			continue
		}

		if (host != "" && rawString(e.Fields, "hostname") == host) ||
			(matcher != "" && rawString(e.Fields, "matcher") == matcher) {
			return true
		}
	}

	return false
}

// CreateCertificateMapEntry provisions an entry under an existing map.
func (m *Mock) CreateCertificateMapEntry(_ context.Context, cfg *cmdriver.Config) (
	*cmdriver.Resource, *cmdriver.Operation, error,
) {
	if cfg.ID == "" {
		return nil, nil, gcperr.MissingID("certificateMapEntries")
	}

	if !entryIDPattern.MatchString(cfg.ID) {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "invalid certificate map entry id %q", cfg.ID)
	}

	if cfg.Location == "" || cfg.Parent == "" {
		return nil, nil, cerrors.New(cerrors.InvalidArgument, "location and certificate map are required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.maps.Has(resourceName(certificateMapsColl, cfg.Project, cfg.Location, cfg.Parent)) {
		return nil, nil, notFoundErr(certificateMapsColl, cfg.Project, cfg.Location, cfg.Parent)
	}

	fields, err := m.validatedEntryFields(cfg.Fields)
	if err != nil {
		return nil, nil, err
	}

	key := resourceName(entryColl(cfg.Parent), cfg.Project, cfg.Location, cfg.ID)
	if m.entries.Has(key) {
		return nil, nil, cerrors.Newf(cerrors.AlreadyExists, "certificate map entry %q already exists", key)
	}

	if m.duplicateMatch(cfg.Project, cfg.Location, cfg.Parent, fields) {
		return nil, nil, cerrors.New(cerrors.AlreadyExists, "a certificate map entry with the same hostname or matcher already exists in the map")
	}

	fields["state"] = json.RawMessage(servingStateActive)
	now := m.opts.Clock.Now().UTC()
	res := cmdriver.Resource{
		Project: cfg.Project, Location: cfg.Location, ID: cfg.ID, Parent: cfg.Parent,
		CreateTime: now, UpdateTime: now, Fields: fields,
	}
	m.entries.Set(key, res.Clone())

	out := res.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "create", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// validatedEntryFields clones the body, drops the output-only state and checks
// the match oneof and certificate references. The caller holds a lock.
func (m *Mock) validatedEntryFields(in map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	fields := maps.Clone(in)
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}

	delete(fields, "state")

	if err := validateEntryMatch(fields); err != nil {
		return nil, err
	}

	certs, err := entryCertificates(fields)
	if err == nil {
		err = m.validateEntryCertificates(certs)
	}

	if err != nil {
		return nil, err
	}

	return fields, nil
}

// GetCertificateMapEntry returns an entry by identity.
func (m *Mock) GetCertificateMapEntry(_ context.Context, project, location, mapID, id string) (*cmdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	r, ok := m.entries.Get(resourceName(entryColl(mapID), project, location, id))
	if !ok {
		return nil, notFoundErr(entryColl(mapID), project, location, id)
	}

	out := r.Clone()

	return &out, nil
}

// ListCertificateMapEntries returns the entries of a map ordered by name.
func (m *Mock) ListCertificateMapEntries(_ context.Context, project, location, mapID string) ([]cmdriver.Resource, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.maps.Has(resourceName(certificateMapsColl, project, location, mapID)) {
		return nil, notFoundErr(certificateMapsColl, project, location, mapID)
	}

	all := m.entries.SortedValues()
	out := make([]cmdriver.Resource, 0, len(all))

	for i := range all {
		if all[i].Project == project && all[i].Location == location && all[i].Parent == mapID {
			out = append(out, all[i].Clone())
		}
	}

	return out, nil
}

// PatchCertificateMapEntry updates description, labels and certificates. The
// match (hostname or matcher) and state are immutable / output-only.
func (m *Mock) PatchCertificateMapEntry(_ context.Context, cfg *cmdriver.Config, mask []string) (
	*cmdriver.Resource, *cmdriver.Operation, error,
) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(entryColl(cfg.Parent), cfg.Project, cfg.Location, cfg.ID)

	r, ok := m.entries.Get(key)
	if !ok {
		return nil, nil, notFoundErr(entryColl(cfg.Parent), cfg.Project, cfg.Location, cfg.ID)
	}

	desired := maps.Clone(cfg.Fields)
	delete(desired, "state")
	delete(desired, "hostname")
	delete(desired, "matcher")

	for _, p := range mask {
		switch maskField(p) {
		case "description", "labels", "certificates":
		default:
			return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "field %q is not updatable on a certificate map entry", p)
		}
	}

	if _, has := desired["certificates"]; has && (len(mask) == 0 || containsField(mask, "certificates")) {
		certs, err := entryCertificates(desired)
		if err == nil {
			err = m.validateEntryCertificates(certs)
		}

		if err != nil {
			return nil, nil, err
		}
	}

	r = r.Clone()
	applyMask(&r, desired, mask)
	r.UpdateTime = m.opts.Clock.Now().UTC()
	m.entries.Set(key, r)

	out := r.Clone()

	op, err := m.newOp(cfg.Project, cfg.Location, "update", key, &out)
	if err != nil {
		return nil, nil, err
	}

	return &out, op, nil
}

// maskField returns the top-level field a mask path names.
func maskField(path string) string {
	field, _, _ := strings.Cut(path, ".")
	return field
}

func containsField(mask []string, field string) bool {
	for _, p := range mask {
		if maskField(p) == field {
			return true
		}
	}

	return false
}

// DeleteCertificateMapEntry removes an entry.
func (m *Mock) DeleteCertificateMapEntry(_ context.Context, project, location, mapID, id string) (*cmdriver.Operation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	key := resourceName(entryColl(mapID), project, location, id)
	if !m.entries.Has(key) {
		return nil, notFoundErr(entryColl(mapID), project, location, id)
	}

	m.entries.Delete(key)

	return m.newOp(project, location, "delete", key, nil)
}

// mapHasEntries reports whether any entry belongs to the map. The caller holds a lock.
func (m *Mock) mapHasEntries(project, location, mapID string) bool {
	for _, e := range m.entries.SortedValues() {
		if e.Project == project && e.Location == location && e.Parent == mapID {
			return true
		}
	}

	return false
}

// certReferenced reports whether any entry references the certificate. The caller holds a lock.
func (m *Mock) certReferenced(project, location, id string) bool {
	full := resourceName(certificatesColl, project, location, id)

	for _, e := range m.entries.SortedValues() {
		certs, _ := entryCertificates(e.Fields)
		for _, c := range certs {
			if c == full {
				return true
			}
		}
	}

	return false
}
