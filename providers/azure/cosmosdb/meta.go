package cosmosdb

import (
	"encoding/json"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

// Offer is the provisioned throughput of a database or container: a manual
// RU/s value, or an autoscale ceiling.
type Offer struct {
	Throughput   int32 `json:"throughput,omitempty"`
	AutoscaleMax int32 `json:"autoscaleMax,omitempty"`
	Autoscale    bool  `json:"autoscale,omitempty"`
	// UpdatedAt is when the offer was last written (the offer's _ts). SetOffer
	// stamps it; an offer from an older snapshot has none.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// ContainerSettings holds the SQL container properties the generic table
// driver has no field for.
type ContainerSettings struct {
	// DefaultTTL is nil when TTL is off, -1 when on without a default expiry.
	DefaultTTL *int32 `json:"defaultTtl,omitempty"`
	// UniqueKeys is one path list per unique key constraint.
	UniqueKeys [][]string `json:"uniqueKeys,omitempty"`
	// IndexingPolicy is kept verbatim so it reads back as written.
	IndexingPolicy map[string]any `json:"indexingPolicy,omitempty"`
}

// MongoCollectionSettings holds the Mongo API collection properties the
// generic table driver has no field for. Indexes are kept as the JSON the
// client sent, since their shape is the ARM wire shape.
type MongoCollectionSettings struct {
	ShardKey             map[string]string `json:"shardKey,omitempty"`
	Indexes              json.RawMessage   `json:"indexes,omitempty"`
	AnalyticalStorageTTL *int32            `json:"analyticalStorageTtl,omitempty"`
}

// Meta is the Cosmos resource state that sits beside the item tables:
// databases, throughput offers, container and collection settings, RBAC role
// definitions and assignments, and server-side scripts. Keys are the
// account-qualified names the wire layer builds ("{account}/{db}" for a
// database, "{account}/{db}/{coll}" for a container). It is part of the
// provider snapshot, so all of it survives serve --persist.
type Meta struct {
	// clock stamps offer writes; nil leaves UpdatedAt as given.
	clock       config.Clock
	mu          sync.RWMutex
	databases   map[string]struct{}
	offers      map[string]Offer
	containers  map[string]ContainerSettings
	mongo       map[string]MongoCollectionSettings
	roleDefs    map[string]map[string]RoleDefinition
	roleAssigns map[string]map[string]RoleAssignment
	scripts     map[string]map[string]Script
}

// NewMeta returns an empty Meta.
func NewMeta() *Meta {
	return &Meta{
		databases:   make(map[string]struct{}),
		offers:      make(map[string]Offer),
		containers:  make(map[string]ContainerSettings),
		mongo:       make(map[string]MongoCollectionSettings),
		roleDefs:    make(map[string]map[string]RoleDefinition),
		roleAssigns: make(map[string]map[string]RoleAssignment),
		scripts:     make(map[string]map[string]Script),
	}
}

// RegisterDatabase records a database, returning false when it already
// existed.
func (s *Meta) RegisterDatabase(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.databases[key]; ok {
		return false
	}

	s.databases[key] = struct{}{}

	return true
}

// DatabaseExists reports whether a database is recorded.
func (s *Meta) DatabaseExists(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, ok := s.databases[key]

	return ok
}

// DeleteDatabase forgets a database and its own offer.
func (s *Meta) DeleteDatabase(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.databases, key)
	delete(s.offers, key)
}

// DatabaseKeys returns every recorded database key, sorted.
func (s *Meta) DatabaseKeys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	keys := make([]string, 0, len(s.databases))
	for k := range s.databases {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// SetOffer stores the offer of a database or container key, stamped with the
// write time.
func (s *Meta) SetOffer(key string, o Offer) {
	if s.clock != nil {
		o.UpdatedAt = s.clock.Now().UTC()
	}

	s.mu.Lock()
	s.offers[key] = o
	s.mu.Unlock()
}

// Offer returns the offer of a database or container key.
func (s *Meta) Offer(key string) (Offer, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	o, ok := s.offers[key]

	return o, ok
}

// OfferKeys returns the keys that carry an offer, sorted.
func (s *Meta) OfferKeys() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	keys := make([]string, 0, len(s.offers))
	for k := range s.offers {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}

// DeleteOffer forgets the offer of a database or container key.
func (s *Meta) DeleteOffer(key string) {
	s.mu.Lock()
	delete(s.offers, key)
	s.mu.Unlock()
}

// SetContainerSettings stores a SQL container's settings.
func (s *Meta) SetContainerSettings(table string, c ContainerSettings) {
	s.mu.Lock()
	s.containers[table] = c
	s.mu.Unlock()
}

// ContainerSettings returns a SQL container's settings (zero when none).
func (s *Meta) ContainerSettings(table string) ContainerSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.containers[table]
}

// SetMongoSettings stores a Mongo collection's settings.
func (s *Meta) SetMongoSettings(table string, c MongoCollectionSettings) {
	s.mu.Lock()
	s.mongo[table] = c
	s.mu.Unlock()
}

// MongoSettings returns a Mongo collection's settings.
func (s *Meta) MongoSettings(table string) (MongoCollectionSettings, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	c, ok := s.mongo[table]

	return c, ok
}

// DeleteContainer forgets everything recorded for one container or
// collection: settings, offer and scripts.
func (s *Meta) DeleteContainer(table string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.containers, table)
	delete(s.mongo, table)
	delete(s.scripts, table)
	delete(s.offers, table)
}

// PurgeAccount forgets every database, container entry, offer and RBAC
// record of a named account. The empty (default) account is never purged.
func (s *Meta) PurgeAccount(account string) {
	if account == "" {
		return
	}

	prefix := account + "/"

	s.mu.Lock()
	defer s.mu.Unlock()

	dropPrefixed(s.databases, prefix)
	dropPrefixed(s.containers, prefix)
	dropPrefixed(s.mongo, prefix)
	dropPrefixed(s.scripts, prefix)
	dropPrefixed(s.offers, prefix)
	delete(s.roleDefs, account)
	delete(s.roleAssigns, account)
}

func dropPrefixed[V any](m map[string]V, prefix string) {
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			delete(m, k)
		}
	}
}

// metaSnapshot is Meta's serialized form.
type metaSnapshot struct {
	Databases   []string                             `json:"databases,omitempty"`
	Offers      map[string]Offer                     `json:"offers,omitempty"`
	Containers  map[string]ContainerSettings         `json:"containers,omitempty"`
	Mongo       map[string]MongoCollectionSettings   `json:"mongo,omitempty"`
	RoleDefs    map[string]map[string]RoleDefinition `json:"roleDefinitions,omitempty"`
	RoleAssigns map[string]map[string]RoleAssignment `json:"roleAssignments,omitempty"`
	Scripts     map[string]map[string]Script         `json:"scripts,omitempty"`
}

func (s *Meta) snapshot() *metaSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := &metaSnapshot{
		Offers:      maps.Clone(s.offers),
		Containers:  maps.Clone(s.containers),
		Mongo:       maps.Clone(s.mongo),
		RoleDefs:    cloneNested(s.roleDefs),
		RoleAssigns: cloneNested(s.roleAssigns),
		Scripts:     cloneNested(s.scripts),
	}

	for k := range s.databases {
		out.Databases = append(out.Databases, k)
	}

	sort.Strings(out.Databases)

	return out
}

func (s *Meta) restore(snap *metaSnapshot) {
	fresh := NewMeta()

	if snap != nil {
		for _, k := range snap.Databases {
			fresh.databases[k] = struct{}{}
		}

		maps.Copy(fresh.offers, snap.Offers)
		maps.Copy(fresh.containers, snap.Containers)
		maps.Copy(fresh.mongo, snap.Mongo)
		maps.Copy(fresh.roleDefs, cloneNested(snap.RoleDefs))
		maps.Copy(fresh.roleAssigns, cloneNested(snap.RoleAssigns))
		maps.Copy(fresh.scripts, cloneNested(snap.Scripts))
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.databases = fresh.databases
	s.offers = fresh.offers
	s.containers = fresh.containers
	s.mongo = fresh.mongo
	s.roleDefs = fresh.roleDefs
	s.roleAssigns = fresh.roleAssigns
	s.scripts = fresh.scripts
}

func cloneNested[V any](in map[string]map[string]V) map[string]map[string]V {
	if in == nil {
		return nil
	}

	out := make(map[string]map[string]V, len(in))
	for k, v := range in {
		out[k] = maps.Clone(v)
	}

	return out
}
