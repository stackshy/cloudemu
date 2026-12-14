// Package athena provides an in-memory mock implementation of AWS Athena: the
// interactive-query control plane. It models workgroups (with their result and
// engine configuration and usage controls), saved (named) queries, query
// executions, and the Data Catalog (databases, tables and registered data
// catalogs). AwsDataCatalog is the Glue Data Catalog wired via SetCatalog.
//
// There is no real Presto/Trino compute plane behind the emulator, so a started
// query execution settles to SUCCEEDED synchronously and CREATE/DROP DATABASE
// DDL statements mutate the Glue catalog directly. Statement types are
// classified from the query text. The implicit "primary" workgroup and the
// default "AwsDataCatalog" data catalog are seeded on construction, matching
// real Athena.
package athena

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/athena/driver"
	mondriver "github.com/stackshy/cloudemu/v2/services/monitoring/driver"
)

// Compile-time check that Mock implements driver.Athena.
var _ driver.Athena = (*Mock)(nil)

// keySep separates the catalog and database segments of a database key.
const keySep = "/"

// minBytesScannedCutoff is Athena's floor for BytesScannedCutoffPerQuery.
const minBytesScannedCutoff = 10_000_000

// Mock is an in-memory implementation of AWS Athena.
type Mock struct {
	workGroups   *memstore.Store[driver.WorkGroup]
	namedQueries *memstore.Store[driver.NamedQuery]
	// preparedStatements is keyed "workgroup/name".
	preparedStatements *memstore.Store[driver.PreparedStatement]
	queryExecutions    *memstore.Store[driver.QueryExecution]
	dataCatalogs       *memstore.Store[driver.DataCatalog]

	// catalog backs AwsDataCatalog. It is the wired Glue catalog, or local when
	// nothing is wired.
	catalog Catalog
	local   *localCatalog

	// legacy holds databases from snapshots taken before the Glue unification,
	// keyed "catalog/name". They are imported into the catalog on the next
	// catalog call, because Glue restores after Athena and would wipe them.
	// legacyMu guards the map. importMu serializes the import so a concurrent
	// caller waits for it to finish.
	legacyMu sync.Mutex
	legacy   map[string]driver.Database
	importMu sync.Mutex

	// mu serializes compound read-modify-write mutations (workgroup update,
	// recursive delete) that span more than one store operation.
	mu sync.Mutex

	// tokenMu guards the client-request-token idempotency index.
	tokenMu sync.Mutex
	tokens  map[string]string // ClientRequestToken -> QueryExecutionId

	// tagsMu guards the resource-tag side map, keyed by resource ARN.
	tagsMu sync.RWMutex
	tags   map[string]map[string]string

	// seq is the monotonic ordering key stamped on each query execution so
	// ListQueryExecutions can return them most-recent-first deterministically.
	seq atomic.Int64

	// monitoring, when wired via SetMonitoring, receives the AWS/Athena query
	// metrics of workgroups that publish CloudWatch metrics.
	monitoring mondriver.Monitoring

	opts *config.Options
}

// New creates a new Athena mock, seeding the implicit "primary" workgroup and
// the default "AwsDataCatalog" data catalog.
func New(opts *config.Options) *Mock {
	m := &Mock{
		workGroups:   memstore.New[driver.WorkGroup](),
		namedQueries: memstore.New[driver.NamedQuery](),

		preparedStatements: memstore.New[driver.PreparedStatement](),
		queryExecutions:    memstore.New[driver.QueryExecution](),
		dataCatalogs:       memstore.New[driver.DataCatalog](),
		local:              newLocalCatalog(opts.AccountID),
		tokens:             map[string]string{},
		tags:               map[string]map[string]string{},
		opts:               opts,
	}
	m.catalog = m.local
	m.seed()

	return m
}

// seed installs the implicit primary workgroup and the default data catalog.
func (m *Mock) seed() {
	primary := driver.WorkGroup{
		Name:         driver.DefaultWorkGroup,
		State:        driver.WorkGroupStateEnabled,
		Description:  "",
		CreationTime: m.now(),
		Configuration: driver.WorkGroupConfiguration{
			EnforceWorkGroupConfiguration:   boolPtr(false),
			PublishCloudWatchMetricsEnabled: boolPtr(true),
			RequesterPaysEnabled:            boolPtr(false),
			EngineVersion:                   resolveEngineVersion(driver.EngineVersion{}),
		},
	}
	m.workGroups.SetIfAbsent(primary.Name, copyWorkGroup(primary))

	m.dataCatalogs.SetIfAbsent(driver.DefaultDataCatalog, driver.DataCatalog{
		Name:       driver.DefaultDataCatalog,
		Type:       driver.DataCatalogTypeGlue,
		Parameters: map[string]string{},
	})
}

func (m *Mock) now() time.Time { return m.opts.Clock.Now().UTC() }

// workGroupARN builds the ARN a workgroup's tags are keyed under, matching the
// ARN the Terraform AWS provider computes for ListTagsForResource.
func (m *Mock) workGroupARN(name string) string {
	return idgen.AWSARN("athena", m.opts.Region, m.opts.AccountID, "workgroup/"+name)
}

// resolveEngineVersion materializes EffectiveEngineVersion from the selected
// version: an explicit non-AUTO selection is echoed as effective; AUTO (or an
// empty selection) resolves to the current default engine version. This mirrors
// real Athena, where omitting EffectiveEngineVersion would leave the workgroup
// perpetually drifting for tools that read it back (Terraform).
func resolveEngineVersion(ev driver.EngineVersion) driver.EngineVersion {
	selected := ev.SelectedEngineVersion
	if selected == "" {
		selected = driver.EngineVersionAuto
	}

	effective := selected
	if strings.EqualFold(selected, driver.EngineVersionAuto) {
		effective = driver.DefaultEffectiveEngineVersion
	}

	return driver.EngineVersion{SelectedEngineVersion: selected, EffectiveEngineVersion: effective}
}

func boolPtr(b bool) *bool { return &b }
