// Package configservice provides an in-memory mock implementation of AWS Config
// (configservice). It models configuration recorders, delivery channels, config
// rules, conformance packs, organization rules/packs, aggregators and
// authorizations, remediation, stored queries, retention, and resource-config
// queries.
//
// While a configuration recorder is recording, the resources of the account's
// other services are recorded as configuration items with a history, a set of
// AWS-managed rules is evaluated against them (see rules.go), and
// changes are published to EventBridge and the delivery channel's SNS topic.
// Rules outside that set, custom Lambda rules and custom policy rules are never
// evaluated here: they stay INSUFFICIENT_DATA until results are reported.
//
// Aggregate queries, organization statuses, proactive resource evaluations and
// remediation executions stay synthesized. Each synthesized method documents
// this on its declaration.
package configservice

import (
	"sync"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/awsevents"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/configservice/driver"
)

// Compile-time check that Mock implements driver.Config.
var _ driver.Config = (*Mock)(nil)

// AWS Config service limits (real defaults).
const (
	maxTags        = 50
	defaultPageLim = 100
	maxPageLim     = 100
	// maxConfigRules is the default per-account, per-region config-rule limit. It
	// includes the rules deployed by conformance packs.
	maxConfigRules = 1000
	// maxConformancePacks is the default per-account conformance-pack limit.
	maxConformancePacks = 50
	// defaultName is the name Config assigns to a customer-managed recorder,
	// delivery channel, or retention configuration when none is supplied.
	defaultName = "default"
)

// recorderData is a stored recorder. Stored values are never edited in place:
// writers go through the edit helpers below, which edit a clone under the
// store's lock.
type recorderData struct {
	rec driver.ConfigurationRecorder
}

// channelData is a stored delivery channel.
type channelData struct {
	ch driver.DeliveryChannel
	// id tells the channel from a later one with the same name, and so the same
	// ARN.
	id string
}

// ruleData is a stored config rule.
type ruleData struct {
	rule  driver.ConfigRule
	evals []driver.Evaluation // synthesized/reported evaluations
	// resultToken is the opaque token currently issued for this rule. In real
	// Config a result token is a large opaque value delivered to a custom rule's
	// Lambda and passed back to PutEvaluations; it is never the rule name. The
	// emulator issues one at create time and refreshes it on
	// StartConfigRulesEvaluation, validating incoming tokens against the registry.
	resultToken string
}

// packData is a stored conformance pack.
type packData struct {
	pack driver.ConformancePack
}

// aggData is a stored configuration aggregator.
type aggData struct {
	agg driver.ConfigurationAggregator
}

// edit runs fn on a clone of the value under k in s and stores the clone when
// fn succeeds; a missing key is notFound(k).
func edit[V any](s *memstore.Store[*V], k string, notFound func(string) error, fn func(*V) error) error {
	found, err := s.Mutate(k, func(p **V) error { return fn(*p) })
	if !found {
		return notFound(k)
	}

	return err
}

func (m *Mock) editRecorder(rd *recorderData, fn func(*recorderData) error) error {
	return edit(m.recorders, rd.rec.Name, noSuchRecorder, fn)
}

func (m *Mock) editChannel(cd *channelData, fn func(*channelData) error) error {
	return edit(m.channels, cd.ch.Name, noSuchDeliveryChannel, fn)
}

func (m *Mock) editRule(rd *ruleData, fn func(*ruleData) error) error {
	return edit(m.rules, rd.rule.ConfigRuleName, noSuchConfigRule, fn)
}

func (m *Mock) editPack(pd *packData, fn func(*packData) error) error {
	return edit(m.packs, pd.pack.ConformancePackName, noSuchConformancePack, fn)
}

func (m *Mock) editAgg(ad *aggData, fn func(*aggData) error) error {
	return edit(m.aggregators, ad.agg.Name, noSuchAggregator, fn)
}

// Mock is an in-memory implementation of AWS Config.
type Mock struct {
	recorders   *memstore.Store[*recorderData]
	channels    *memstore.Store[*channelData]
	rules       *memstore.Store[*ruleData]
	packs       *memstore.Store[*packData]
	aggregators *memstore.Store[*aggData]
	orgRules    *memstore.Store[*driver.OrganizationConfigRule]
	orgPacks    *memstore.Store[*driver.OrganizationConformancePack]
	remediation *memstore.Store[*driver.RemediationConfiguration] // keyed by rule name
	storedQuery *memstore.Store[*driver.StoredQuery]
	retention   *memstore.Store[*driver.RetentionConfiguration]
	resources   *memstore.Store[*driver.ConfigurationItem] // keyed by type/id (PutResourceConfig)
	connectors  *memstore.Store[*connectorData]

	// history holds every item recorded for a resource, oldest first, keyed like
	// resources. It outlives the resource.
	history *memstore.Store[[]driver.ConfigurationItem]

	// recMu serializes changes to resources and history. It is never held while
	// the inventory is read: listing another service can publish an event whose
	// target reads Config again.
	recMu sync.Mutex

	// reads orders the inventory reads. Guarded by recMu.
	reads readOrder

	// evalMu serializes managed-rule evaluation, so an evaluation that read older
	// items never overwrites the result of a newer one.
	evalMu sync.Mutex

	// The seams below are wired once by the provider factory. Each is optional.
	inventory     Inventory
	templates     TemplateFetcher
	snapshotStore SnapshotStore
	topics        TopicPublisher
	events        awsevents.Emitter

	// authMu guards the aggregation-authorization and remediation-exception
	// secondary collections which are slices rather than keyed stores.
	authMu         sync.RWMutex
	authorizations []driver.AggregationAuthorization
	remExceptions  map[string][]driver.RemediationException // rule name -> exceptions

	// createMu serializes the one-per-account create paths (recorders and
	// delivery channels) so the "at most one" cap holds under concurrent creates
	// with DIFFERENT names. A per-store scan+insert is otherwise not atomic:
	// SetIfAbsent only dedups the SAME key, so two distinct names would each pass
	// the scan and both insert. Held across scan+insert only, never across a read.
	createMu sync.Mutex

	// evalTokens maps opaque PutEvaluations result tokens to the config rule they
	// were issued for (by StartConfigRulesEvaluation). Guarded by createMu is
	// wrong scope, so it has its own lock.
	tokenMu    sync.RWMutex
	evalTokens map[string]string // resultToken -> config rule name

	opts *config.Options
}

type connectorData struct {
	name              string
	arn               string
	connectorAgentArn string
}

// New creates a new AWS Config mock with the given configuration options.
func New(opts *config.Options) *Mock {
	return &Mock{
		recorders:     memstore.New[*recorderData](),
		channels:      memstore.New[*channelData](),
		rules:         memstore.New[*ruleData](),
		packs:         memstore.New[*packData](),
		aggregators:   memstore.New[*aggData](),
		orgRules:      memstore.New[*driver.OrganizationConfigRule](),
		orgPacks:      memstore.New[*driver.OrganizationConformancePack](),
		remediation:   memstore.New[*driver.RemediationConfiguration](),
		storedQuery:   memstore.New[*driver.StoredQuery](),
		retention:     memstore.New[*driver.RetentionConfiguration](),
		resources:     memstore.New[*driver.ConfigurationItem](),
		connectors:    memstore.New[*connectorData](),
		history:       memstore.New[[]driver.ConfigurationItem](),
		remExceptions: map[string][]driver.RemediationException{},
		evalTokens:    map[string]string{},
		opts:          opts,
	}
}
