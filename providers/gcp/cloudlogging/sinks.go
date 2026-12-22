package cloudlogging

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// Compile-time check that Mock implements the optional GCP-only surface.
var _ driver.GCPLogging = (*Mock)(nil)

const (
	// sharedWriterIdentity is the writer of a sink that did not ask for a
	// unique identity.
	sharedWriterIdentity = "serviceAccount:cloud-logs@system.gserviceaccount.com"

	defaultSinkID  = "_Default"
	requiredSinkID = "_Required"

	loggingDestination = "logging.googleapis.com/"

	maxSinkExclusions = 50
)

// requiredLogIDs are the audit logs that always go to the _Required bucket.
func requiredLogIDs() []string {
	return []string{
		"cloudaudit.googleapis.com/activity",
		"externalaudit.googleapis.com/activity",
		"cloudaudit.googleapis.com/system_event",
		"externalaudit.googleapis.com/system_event",
		"cloudaudit.googleapis.com/access_transparency",
		"externalaudit.googleapis.com/access_transparency",
	}
}

func requiredLog(logID string) bool { return slices.Contains(requiredLogIDs(), logID) }

func requiredSinkFilter() string {
	terms := make([]string, 0, len(requiredLogIDs()))
	for _, id := range requiredLogIDs() {
		terms = append(terms, `LOG_ID("`+id+`")`)
	}

	return strings.Join(terms, " OR ")
}

func defaultSinkFilter() string {
	terms := make([]string, 0, len(requiredLogIDs()))
	for _, id := range requiredLogIDs() {
		terms = append(terms, `NOT LOG_ID("`+id+`")`)
	}

	return strings.Join(terms, " AND ")
}

func resourceKey(parent, name string) string {
	return storeProject(parent) + "/" + name
}

var (
	sinkNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_\-.]{0,99}$`)

	destinationPattern = regexp.MustCompile(`^(storage\.googleapis\.com/[a-z0-9][a-z0-9_\-.]{0,220}` +
		`|bigquery\.googleapis\.com/projects/[^/]+/datasets/[A-Za-z0-9_]+` +
		`|pubsub\.googleapis\.com/projects/[^/]+/topics/[^/]+` +
		`|logging\.googleapis\.com/projects/[^/]+(/locations/[^/]+/buckets/[^/]+)?)$`)

	serviceAccountPattern = regexp.MustCompile(`^serviceAccount:[^@\s]+@[^@\s]+$`)
)

// SetProjectNumbers wires the lookup of a project's number, which unique sink
// writer identities are built from.
func (m *Mock) SetProjectNumbers(fn func(project string) string) {
	m.projectNumber = fn
}

// ensureDefaultSinks provisions the _Required and _Default sinks every parent
// has.
func (m *Mock) ensureDefaultSinks(parent string) {
	now := m.opts.Clock.Now().UTC()

	for _, s := range []struct{ name, filter string }{
		{requiredSinkID, requiredSinkFilter()},
		{defaultSinkID, defaultSinkFilter()},
	} {
		m.sinks.SetIfAbsent(resourceKey(parent, s.name), &driver.LogSink{
			Name:        s.name,
			Filter:      s.filter,
			Destination: loggingDestination + parentName(parent) + "/locations/global/buckets/" + s.name,
			CreatedAt:   now,
			UpdatedAt:   now,
		})
	}
}

func checkFilter(filter string) error {
	_, err := parseFilter(filter)

	return err
}

func checkSink(s *driver.LogSink) error {
	if s.Destination == "" {
		return errors.New(errors.InvalidArgument, "sink destination is required")
	}

	if !destinationPattern.MatchString(s.Destination) {
		return errors.Newf(errors.InvalidArgument, "Invalid sink destination: %q", s.Destination)
	}

	if err := checkFilter(s.Filter); err != nil {
		return err
	}

	if len(s.Exclusions) > maxSinkExclusions {
		return errors.Newf(errors.InvalidArgument, "A sink can have at most %d exclusions.", maxSinkExclusions)
	}

	seen := map[string]bool{}

	for i := range s.Exclusions {
		if err := checkExclusion(&s.Exclusions[i]); err != nil {
			return err
		}

		if seen[s.Exclusions[i].Name] {
			return errors.Newf(errors.InvalidArgument, "Duplicate exclusion name %q.", s.Exclusions[i].Name)
		}

		seen[s.Exclusions[i].Name] = true
	}

	return nil
}

func checkInterceptChildren(parent string, s *driver.LogSink) error {
	if !strings.HasPrefix(parent, "organizations/") && !strings.HasPrefix(parent, "folders/") && s.InterceptChildren {
		return errors.New(errors.InvalidArgument, "intercept_children is only valid for organization and folder sinks")
	}

	if s.InterceptChildren && !s.IncludeChildren {
		return errors.New(errors.InvalidArgument, "intercept_children requires include_children")
	}

	return nil
}

// writerFor resolves the writer identity of a sink. requested is "" for the
// shared account, "unique" for a per-parent service agent, or a caller's own
// service account. A sink into a log bucket of its own project needs none.
func (m *Mock) writerFor(parent, destination, requested string) (string, error) {
	sameProjectBucket := strings.HasPrefix(destination, loggingDestination+parentName(parent)+"/locations/")

	switch {
	case requested == driver.UniqueWriterIdentity:
		if sameProjectBucket {
			return "", nil
		}

		return m.uniqueWriter(parent), nil
	case requested != "":
		if !serviceAccountPattern.MatchString(requested) {
			return "", errors.New(errors.InvalidArgument, `custom_writer_identity must be "serviceAccount:some@email"`)
		}

		return requested, nil
	case sameProjectBucket:
		return "", nil
	default:
		return sharedWriterIdentity, nil
	}
}

func (m *Mock) uniqueWriter(parent string) string {
	kind, id, ok := strings.Cut(parent, "/")
	if !ok {
		number := parent
		if m.projectNumber != nil {
			number = m.projectNumber(parent)
		}

		return "serviceAccount:service-" + number + "@gcp-sa-logging.iam.gserviceaccount.com"
	}

	return "serviceAccount:service-" + strings.TrimSuffix(kind, "s") + "-" + id + "@gcp-sa-logging.iam.gserviceaccount.com"
}

// CreateSink stores a new export sink. sink.WriterIdentity carries the
// requested identity (see writerFor).
func (m *Mock) CreateSink(_ context.Context, parent string, sink *driver.LogSink) (*driver.LogSink, error) {
	m.ensureDefaultSinks(parent)

	if !sinkNamePattern.MatchString(sink.Name) {
		return nil, errors.Newf(errors.InvalidArgument, "Invalid sink name: %q", sink.Name)
	}

	if err := checkSink(sink); err != nil {
		return nil, err
	}

	if err := checkInterceptChildren(parent, sink); err != nil {
		return nil, err
	}

	writer, err := m.writerFor(parent, sink.Destination, sink.WriterIdentity)
	if err != nil {
		return nil, err
	}

	now := m.opts.Clock.Now().UTC()

	stored := cloneSink(sink)
	stored.WriterIdentity = writer
	stored.CreatedAt, stored.UpdatedAt = now, now
	stampExclusions(stored.Exclusions, nil, now)

	if !m.sinks.SetIfAbsent(resourceKey(parent, sink.Name), stored) {
		return nil, errors.Newf(errors.AlreadyExists, "Sink %s already exists.", sink.Name)
	}

	return cloneSink(stored), nil
}

func cloneSink(s *driver.LogSink) *driver.LogSink {
	out := *s
	out.Exclusions = slices.Clone(s.Exclusions)

	return &out
}

// stampExclusions keeps the createTime of an exclusion that already existed.
func stampExclusions(next, prev []driver.LogExclusion, now time.Time) {
	for i := range next {
		next[i].CreatedAt, next[i].UpdatedAt = now, now

		for j := range prev {
			if prev[j].Name == next[i].Name {
				next[i].CreatedAt = prev[j].CreatedAt
			}
		}
	}
}

// GetSink returns a sink.
func (m *Mock) GetSink(_ context.Context, parent, name string) (*driver.LogSink, error) {
	m.ensureDefaultSinks(parent)

	s, ok := m.sinks.Get(resourceKey(parent, name))
	if !ok {
		return nil, errors.Newf(errors.NotFound, "Sink %s does not exist", name)
	}

	return cloneSink(s), nil
}

// ListSinks lists the sinks of a parent in name order.
func (m *Mock) ListSinks(_ context.Context, parent string) ([]driver.LogSink, error) {
	m.ensureDefaultSinks(parent)

	return sorted(m.sinks, resourceKey(parent, ""), func(s *driver.LogSink) driver.LogSink {
		return *cloneSink(s)
	}), nil
}

// UpdateSink applies a masked update. The _Required sink cannot be changed.
func (m *Mock) UpdateSink(_ context.Context, parent, name string, update *driver.SinkUpdate) (*driver.LogSink, error) {
	m.ensureDefaultSinks(parent)

	if name == requiredSinkID {
		return nil, errors.Newf(errors.FailedPrecondition, "Sink %s cannot be modified.", name)
	}

	var (
		result *driver.LogSink
		opErr  error
	)

	found := m.sinks.Update(resourceKey(parent, name), func(existing *driver.LogSink) *driver.LogSink {
		next, err := m.applySinkUpdate(parent, existing, update)
		if err != nil {
			opErr = err
			return existing
		}

		result = cloneSink(next)

		return next
	})

	if !found {
		return nil, errors.Newf(errors.NotFound, "Sink %s does not exist", name)
	}

	return result, opErr
}

func (m *Mock) applySinkUpdate(
	parent string, existing *driver.LogSink, u *driver.SinkUpdate,
) (*driver.LogSink, error) {
	next := cloneSink(existing)
	now := m.opts.Clock.Now().UTC()

	setIf(u.SetDestination, &next.Destination, u.Destination)
	setIf(u.SetFilter, &next.Filter, u.Filter)
	setIf(u.SetDescription, &next.Description, u.Description)
	setIf(u.SetDisabled, &next.Disabled, u.Disabled)
	setIf(u.SetIncludeChildren, &next.IncludeChildren, u.IncludeChildren)
	setIf(u.SetIntercept, &next.InterceptChildren, u.InterceptChildren)
	setIf(u.SetUsePartitioned, &next.UsePartitionedTables, u.UsePartitioned)

	if u.SetExclusions {
		next.Exclusions = slices.Clone(u.Exclusions)
		stampExclusions(next.Exclusions, existing.Exclusions, now)
	}

	if err := checkSink(next); err != nil {
		return nil, err
	}

	if err := checkInterceptChildren(parent, next); err != nil {
		return nil, err
	}

	if u.WriterIdentity != "" {
		writer, err := m.writerFor(parent, next.Destination, u.WriterIdentity)
		if err != nil {
			return nil, err
		}

		next.WriterIdentity = writer
	}

	next.UpdatedAt = now

	return next, nil
}

func setIf[T any](set bool, dst *T, v T) {
	if set {
		*dst = v
	}
}

// DeleteSink removes a user sink.
func (m *Mock) DeleteSink(_ context.Context, parent, name string) error {
	m.ensureDefaultSinks(parent)

	if name == requiredSinkID || name == defaultSinkID {
		return errors.Newf(errors.FailedPrecondition, "Sink %s cannot be deleted.", name)
	}

	if !m.sinks.Delete(resourceKey(parent, name)) {
		return errors.Newf(errors.NotFound, "Sink %s does not exist", name)
	}

	return nil
}

// sinkAccepts reports whether a sink takes an entry: enabled, its filter
// matches and none of its exclusions do.
func sinkAccepts(s *driver.LogSink, r *record) bool {
	if s.Disabled {
		return false
	}

	if !matches(s.Filter, r) {
		return false
	}

	for i := range s.Exclusions {
		if !s.Exclusions[i].Disabled && matches(s.Exclusions[i].Filter, r) {
			return false
		}
	}

	return true
}

// matches evaluates a stored filter. An unparseable one (restored from an old
// snapshot) matches nothing.
func matches(filter string, r *record) bool {
	n, err := parseFilter(filter)

	return err == nil && (n == nil || n.match(r))
}

// inBucket reports whether an entry is routed to a log bucket of the parent.
func (m *Mock) inBucket(parent, bucket string, r *record) bool {
	required := requiredLog(logIDOf(r.entry.LogName))

	if bucket == requiredBucketID || bucket == defaultBucketID && required {
		return bucket == requiredBucketID && required
	}

	m.ensureDefaultSinks(parent)

	suffix := "/locations/"
	prefix := resourceKey(parent, "")

	for key, s := range m.sinks.All() {
		if !strings.HasPrefix(key, prefix) || !strings.HasPrefix(s.Destination, loggingDestination+parentName(parent)+suffix) {
			continue
		}

		if strings.HasSuffix(s.Destination, "/buckets/"+bucket) && sinkAccepts(s, r) {
			return true
		}
	}

	return false
}

// stored reports whether any log bucket keeps the entry. Audit logs always
// land in _Required, which nothing can exclude them from.
func (m *Mock) stored(parent string, e *driver.GCPLogEntry) bool {
	if requiredLog(logIDOf(e.LogName)) {
		return true
	}

	m.ensureDefaultSinks(parent)

	r := newRecord(e)
	prefix := resourceKey(parent, "")

	for key, s := range m.sinks.All() {
		if s.Name == requiredSinkID || !strings.HasPrefix(key, prefix) {
			continue
		}

		if strings.HasPrefix(s.Destination, loggingDestination+parentName(parent)+"/locations/") && sinkAccepts(s, r) {
			return true
		}
	}

	return false
}
