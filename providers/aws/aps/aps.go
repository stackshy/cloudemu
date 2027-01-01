// Package aps provides an in-memory mock of the Amazon Managed Service for
// Prometheus (APS) control plane: workspaces plus their child resources
// (rule-groups namespaces, alert-manager definition, logging and query-logging
// configurations, workspace configuration, resource policy, anomaly detectors),
// managed collectors (scrapers) and resource tagging. A workspace is created
// immediately in the ACTIVE state with a stable arn, workspaceId (ws-<uuid>),
// prometheusEndpoint and createdAt; the other resources are likewise created
// ACTIVE. With config.WithAsyncSettle they report CREATING/UPDATING first.
// Definition blobs are validated and then carried verbatim so they round-trip
// byte-for-byte. Ingesting, scraping and querying Prometheus metrics is out of
// scope: this is a control-plane-only surface.
package aps

import (
	"bytes"
	"context"
	"encoding/base64"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idempotency"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/settle"
	"github.com/stackshy/cloudemu/v2/services/aps/driver"
)

// Compile-time check that Mock implements driver.APS.
var _ driver.APS = (*Mock)(nil)

// defaultMaxResults caps a page when the caller requests none.
const defaultMaxResults = 100

// Resource segments of the taggable APS ARN kinds. They double as the
// resourceType reported on exceptions.
const (
	kindWorkspace           = "workspace"
	kindRuleGroupsNamespace = "rulegroupsnamespace"
	kindAnomalyDetector     = "anomalydetector"
	kindScraper             = "scraper"
)

// workspaceIDPrefix is the AWS-assigned prefix on a workspace id (ws-<uuid>).
const workspaceIDPrefix = "ws-"

// Mock is an in-memory implementation of the Amazon APS control plane.
type Mock struct {
	workspaces *memstore.Store[driver.Workspace]
	scrapers   *memstore.Store[driver.Scraper]

	// createMu makes the count-then-insert of a quota-limited create atomic.
	createMu sync.Mutex

	// workspaceTokens dedups the clientToken of CreateWorkspace and CreateScraper
	// (a retry would otherwise mint a second resource); rgTokens dedups the
	// creates under a workspace, scoped by operation or name and workspace (a
	// retry would otherwise hit a spurious conflict). The API reference documents
	// no token lifetime, so both use idempotency.DefaultTTL.
	workspaceTokens *idempotency.Store
	rgTokens        *idempotency.Store

	opts *config.Options

	writes *memstore.Counter // of the whole state, for Generation
}

// New creates a new APS mock with the given configuration options.
func New(opts *config.Options) *Mock {
	writes := memstore.NewCounter()
	counted := memstore.WithCounter(writes)

	return &Mock{
		writes:          writes,
		workspaces:      memstore.New[driver.Workspace](counted),
		scrapers:        memstore.New[driver.Scraper](counted),
		workspaceTokens: idempotency.New(idempotency.DefaultTTL),
		rgTokens:        idempotency.New(idempotency.DefaultTTL),
		opts:            opts,
	}
}

func (m *Mock) now() time.Time {
	return m.opts.Clock.Now().UTC()
}

// newWorkspaceID mints a fresh ws-<uuid> workspace id.
func newWorkspaceID() string {
	return workspaceIDPrefix + idgen.UUID()
}

// workspaceARN mints the stable ARN reported for a workspace.
func (m *Mock) workspaceARN(id string) string {
	return idgen.AWSARN("aps", m.opts.Region, m.opts.AccountID, kindWorkspace+"/"+id)
}

// ruleGroupsNamespaceARN mints the stable ARN reported for a rule-groups
// namespace under a workspace.
func (m *Mock) ruleGroupsNamespaceARN(workspaceID, name string) string {
	return idgen.AWSARN("aps", m.opts.Region, m.opts.AccountID,
		kindRuleGroupsNamespace+"/"+workspaceID+"/"+name)
}

// prometheusEndpoint mints the stable Prometheus endpoint for a workspace.
func (m *Mock) prometheusEndpoint(id string) string {
	return "https://aps-workspaces." + m.opts.Region + ".amazonaws.com/workspaces/" + id + "/"
}

// observe overlays the async-settle window on a resource's stored final status:
// CREATING after a create and UPDATING after an update, until the window
// elapses. It is derived from the stored state, so there is no separate
// window state to clean up or persist. With async settling off it returns final.
func (m *Mock) observe(final string, updated bool, modified time.Time) string {
	interim := driver.StatusCreating
	if updated {
		interim = driver.StatusUpdating
	}

	return settle.Pending(interim, modified, m.opts.SettleDuration(settle.DefaultPrometheusSettle)).Observe(m.now(), final)
}

// checkSettled refuses a write on a resource that is still CREATING or UPDATING.
func checkSettled(kind, id, status string) error {
	if status != driver.StatusActive {
		return conflict(kind, id, "%s %s is in the %s state, it must be ACTIVE", kind, id, status)
	}

	return nil
}

// changeWorkspace is updateWorkspace for the operations that need the workspace
// to be ACTIVE: all but tagging, which has no ConflictException.
func (m *Mock) changeWorkspace(id string, fn func(w *driver.Workspace) error) error {
	return m.updateWorkspace(id, func(w *driver.Workspace) error {
		if err := checkSettled(kindWorkspace, id, m.viewWorkspace(w).Status); err != nil {
			return err
		}

		return fn(w)
	})
}

// updateWorkspace applies fn to a private deep copy of the workspace and stores
// the result if fn succeeds. Stored maps are therefore never mutated in place,
// so a reader still holding a previously fetched workspace cannot race a writer.
func (m *Mock) updateWorkspace(id string, fn func(w *driver.Workspace) error) error {
	var err error

	ok := m.workspaces.Update(id, func(w driver.Workspace) driver.Workspace {
		next := copyWorkspace(&w)
		if err = fn(&next); err != nil {
			return w
		}

		return next
	})
	if !ok {
		return workspaceNotFound(id)
	}

	return err
}

// getWorkspace returns the stored workspace. The result shares the stored maps
// and must not be mutated or handed to a caller.
func (m *Mock) getWorkspace(id string) (driver.Workspace, error) {
	w, ok := m.workspaces.Get(id)
	if !ok {
		return driver.Workspace{}, workspaceNotFound(id)
	}

	return w, nil
}

// paginate returns the offset window and next token for a slice of length n,
// honoring an opaque numeric offset token.
func paginate(n int, page driver.Page) (start, end int, next string) {
	start = decodeToken(page.NextToken)
	if start > n {
		start = n
	}

	limit := int(page.MaxResults)
	if limit <= 0 {
		limit = defaultMaxResults
	}

	end = start + limit
	if end >= n {
		return start, n, ""
	}

	return start, end, encodeToken(end)
}

// encodeToken encodes a numeric list offset as an opaque pagination token.
func encodeToken(offset int) string {
	return strconv.Itoa(offset)
}

// decodeToken decodes an opaque pagination token to a numeric offset. An empty
// or malformed token decodes to 0 (start from the beginning).
func decodeToken(token string) int {
	if token == "" {
		return 0
	}

	n, err := strconv.Atoi(token)
	if err != nil || n < 0 {
		return 0
	}

	return n
}

// Field limits from the APS service model.
const (
	maxAliasLen         = 100
	maxNamespaceNameLen = 128
	maxPageSize         = 1000
)

var (
	clientTokenPattern  = regexp.MustCompile(`^[\x21-\x7e]{1,64}$`)
	alphanumericPattern = regexp.MustCompile(`[0-9A-Za-z]`)
	namePattern         = regexp.MustCompile(`^[0-9A-Za-z][-.0-9A-Z_a-z]*$`)
	labelNamePattern    = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	metricNamePattern   = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	logGroupArnPattern  = regexp.MustCompile(`^arn:aws[a-z0-9-]*:logs:[a-z0-9-]+:\d{12}:log-group:[A-Za-z0-9.\-_#/]{1,512}:\*$`)
)

// metricNameLabel is the reserved label holding a series' metric name.
const metricNameLabel = "__name__"

// cleanWorkspaceAlias checks a workspace alias and trims the blank space around
// it. An empty alias means none.
func cleanWorkspaceAlias(alias string) (string, error) {
	if utf8.RuneCountInString(alias) > maxAliasLen {
		return "", validation("alias", "alias must have length less than or equal to %d", maxAliasLen)
	}

	return strings.TrimSpace(alias), nil
}

// checkNamespaceName checks a rule-groups namespace name: 1-128 characters on
// one line, at least one of them alphanumeric.
func checkNamespaceName(name string) error {
	switch {
	case name == "":
		return validation("name", "name is required")
	case utf8.RuneCountInString(name) > maxNamespaceNameLen:
		return validation("name", "name must have length less than or equal to %d", maxNamespaceNameLen)
	case strings.ContainsAny(name, "\r\n") || !alphanumericPattern.MatchString(name):
		return validation("name", "name %q must contain an alphanumeric character and no line breaks", name)
	default:
		return nil
	}
}

// checkAlias checks an optional scraper or anomaly detector alias.
func checkAlias(alias string, maxLen int) error {
	if len(alias) > maxLen {
		return validation("alias", "alias must have length less than or equal to %d", maxLen)
	}

	if !namePattern.MatchString(alias) {
		return validation("alias", "alias %q must satisfy the pattern [0-9A-Za-z][-.0-9A-Z_a-z]*", alias)
	}

	return nil
}

// checkLogGroupArn checks a CloudWatch Logs log group ARN, which APS requires to
// end in ":*".
func checkLogGroupArn(arn string) error {
	if !logGroupArnPattern.MatchString(arn) {
		return validation("logGroupArn", "logGroupArn %q is not a CloudWatch Logs log group ARN ending in \":*\"", arn)
	}

	return nil
}

func isLabelName(s string) bool {
	return labelNamePattern.MatchString(s)
}

// checkClientToken checks the client token of a request, 1 to 64 printable ASCII
// characters: inputToken is the one in its input, which is empty when it has
// none, and ctx may carry one on any operation.
func checkClientToken(ctx context.Context, inputToken string) error {
	sent, ok := driver.ClientTokenFrom(ctx)
	if (ok && !clientTokenPattern.MatchString(sent)) || (inputToken != "" && !clientTokenPattern.MatchString(inputToken)) {
		return validation("clientToken", "clientToken must be 1 to 64 characters long and match the pattern [!-~]+")
	}

	return nil
}

// updateOnce runs an update unless the client token on ctx shows that it already
// ran; a retry then gets the resource as it is now, so it cannot undo a later
// update. scope names the operation and the resource.
func updateOnce[T any](
	ctx context.Context, m *Mock, scope []string, current, update func() (T, error),
) (T, error) {
	token, _ := driver.ClientTokenFrom(ctx)

	return idempotency.Do(ctx, m.rgTokens, idempotency.Scoped(token, scope...), m.now(),
		func(context.Context, string) (T, error) { return current() }, update,
		func(T) string { return scope[len(scope)-1] })
}

// checkPage checks the page size of a list operation. Zero means the default.
func checkPage(page driver.Page) error {
	if page.MaxResults < 0 || page.MaxResults > maxPageSize {
		return validation("maxResults", "maxResults must be between 1 and %d", maxPageSize)
	}

	return nil
}

// maxDefinitionBytes is the (non-adjustable) size limit of a rule-groups
// namespace or alert-manager definition file. The same limit is applied to a
// scrape configuration, for which AWS documents none.
const maxDefinitionBytes = 1_000_000

// decodeDefinition decodes the base64 blob a caller sent for a required YAML
// definition.
func decodeDefinition(field, data string) ([]byte, error) {
	if data == "" {
		return nil, validation(field, "%s is required", field)
	}

	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		return nil, validation(field, "%s is not valid base64: %v", field, err)
	}

	if len(raw) > maxDefinitionBytes {
		return nil, validation(field, "%s must not be larger than %d bytes", field, maxDefinitionBytes)
	}

	return raw, nil
}

// decodeStrictYAML decodes one YAML document into out, rejecting unknown and
// duplicate keys.
func decodeStrictYAML(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)

	return dec.Decode(out)
}

// promDurationPattern is the Prometheus duration syntax, e.g. 1h30m. The units
// are optional but ordered.
var promDurationPattern = regexp.MustCompile(
	`^(?:(\d+)y)?(?:(\d+)w)?(?:(\d+)d)?(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?(?:(\d+)ms)?$`)

// promDurationUnits returns the unit of each promDurationPattern group.
func promDurationUnits() []time.Duration {
	const (
		day  = 24 * time.Hour
		week = 7 * day
		year = 365 * day
	)

	return []time.Duration{year, week, day, time.Hour, time.Minute, time.Second, time.Millisecond}
}

// parsePromDuration parses a Prometheus duration. It reports false for a
// malformed or overflowing one.
func parsePromDuration(s string) (time.Duration, bool) {
	if s == "0" {
		return 0, true
	}

	groups := promDurationPattern.FindStringSubmatch(s)
	if s == "" || groups == nil {
		return 0, false
	}

	var total time.Duration

	for i, unit := range promDurationUnits() {
		if groups[i+1] == "" {
			continue
		}

		n, err := strconv.ParseInt(groups[i+1], 10, 64)
		if err != nil || n > (math.MaxInt64-int64(total))/int64(unit) {
			return 0, false
		}

		total += time.Duration(n) * unit
	}

	return total, true
}
