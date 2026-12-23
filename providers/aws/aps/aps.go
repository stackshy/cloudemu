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
	"strconv"
	"sync"
	"time"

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

	// workspaceTokens dedups CreateWorkspace's clientToken (a retry would
	// otherwise mint a second workspace); rgTokens dedups
	// CreateRuleGroupsNamespace's, scoped to workspace+name (a retry would
	// otherwise hit a spurious name conflict). childTokens does the same for the
	// other creates under a workspace, scoped by operation and workspace, and
	// scraperTokens for CreateScraper. The API reference documents no token
	// lifetime, so all use idempotency.DefaultTTL.
	workspaceTokens *idempotency.Store
	rgTokens        *idempotency.Store
	childTokens     *idempotency.Store
	scraperTokens   *idempotency.Store

	opts *config.Options
}

// New creates a new APS mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		workspaces:      memstore.New[driver.Workspace](),
		scrapers:        memstore.New[driver.Scraper](),
		workspaceTokens: idempotency.New(idempotency.DefaultTTL),
		rgTokens:        idempotency.New(idempotency.DefaultTTL),
		childTokens:     idempotency.New(idempotency.DefaultTTL),
		scraperTokens:   idempotency.New(idempotency.DefaultTTL),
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
// CREATING after a create and UPDATING after a later change, until the window
// elapses. It is derived from the stored timestamps, so there is no separate
// window state to clean up or persist. With async settling off it returns final.
func (m *Mock) observe(final string, created, modified time.Time) string {
	interim := driver.StatusCreating
	if modified.After(created) {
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
