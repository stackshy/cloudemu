package cosmosdb

import (
	"maps"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Meta is the Cosmos resource state that sits beside the item tables:
// databases, throughput offers, container and collection settings, RBAC role
// definitions and assignments, and server-side scripts. Keys are the
// account-qualified names the wire layer builds ("{account}/{db}" for a
// database, "{account}/{db}/{coll}" for a container). It is part of the
// provider snapshot, so all of it survives serve --persist.
type Meta struct {
	// clock stamps every write; a resource's _ts is its last stamp. Without a
	// clock no write time is kept.
	clock config.Clock
	// childDeleted hears of each deleted child of an account: its ARM type and
	// name. It is called without s.mu, and is nil in a store of its own.
	childDeleted func(account, kind, name string)

	mu sync.RWMutex
	// databases and containerTimes hold each resource's last create or replace.
	databases      map[string]time.Time
	containerTimes map[string]time.Time
	offers         map[string]driver.CosmosOffer
	containers     map[string]driver.CosmosContainerSettings
	mongo          map[string]driver.CosmosMongoCollectionSettings
	roleDefs       map[string]map[string]driver.CosmosRoleDefinition
	roleAssigns    map[string]map[string]driver.CosmosRoleAssignment
	scripts        map[string]map[string]driver.CosmosScript
}

// NewMeta returns an empty Meta that takes its write times from clock. A nil
// clock is for a store that holds only RBAC records, which carry none.
func NewMeta(clock config.Clock) *Meta {
	return &Meta{
		clock:          clock,
		databases:      make(map[string]time.Time),
		containerTimes: make(map[string]time.Time),
		offers:         make(map[string]driver.CosmosOffer),
		containers:     make(map[string]driver.CosmosContainerSettings),
		mongo:          make(map[string]driver.CosmosMongoCollectionSettings),
		roleDefs:       make(map[string]map[string]driver.CosmosRoleDefinition),
		roleAssigns:    make(map[string]map[string]driver.CosmosRoleAssignment),
		scripts:        make(map[string]map[string]driver.CosmosScript),
	}
}

func (s *Meta) now() time.Time {
	if s.clock == nil {
		return time.Time{}
	}

	return s.clock.Now().UTC()
}

// RegisterDatabase records a new database, returning false when it already
// existed.
func (s *Meta) RegisterDatabase(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.databases[key]; ok {
		return false
	}

	s.databases[key] = s.now()

	return true
}

// PutDatabase creates or replaces a database.
func (s *Meta) PutDatabase(key string) {
	s.mu.Lock()
	s.databases[key] = s.now()
	s.mu.Unlock()
}

// DatabaseUpdatedAt returns when a database was last created or replaced.
func (s *Meta) DatabaseUpdatedAt(key string) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.databases[key]
}

// DatabaseExists reports whether a database is recorded.
func (s *Meta) DatabaseExists(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	_, ok := s.databases[key]

	return ok
}

// DatabaseMissing is the refusal of a database that DatabaseExists did not find.
func (*Meta) DatabaseMissing(string) error {
	return cerrors.New(cerrors.NotFound, "database not found")
}

// DatabaseTaken is the refusal of a database that RegisterDatabase found.
func (*Meta) DatabaseTaken(string) error {
	return cerrors.New(cerrors.AlreadyExists, "Database with specified id already exists.")
}

// CheckOffer answers not found for a resource without its own throughput.
func (s *Meta) CheckOffer(key string) error {
	if _, ok := s.Offer(key); !ok {
		return cerrors.New(cerrors.NotFound, "offer not found")
	}

	return nil
}

// CheckThroughput refuses an update that sets no throughput.
func (*Meta) CheckThroughput(o *driver.CosmosOffer) error {
	if o == nil {
		return cerrors.New(cerrors.InvalidArgument, "properties.resource is required")
	}

	if o.Throughput <= 0 && o.AutoscaleMax <= 0 {
		return cerrors.New(cerrors.InvalidArgument, "either throughput or autoscaleSettings.maxThroughput is required")
	}

	return nil
}

// DeleteDatabase forgets a database and its own offer.
func (s *Meta) DeleteDatabase(key string) {
	account, name, _ := strings.Cut(key, "/")
	defer s.reportDeleted(account, name, databaseTypes()...)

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
// write time, and returns it as stored.
func (s *Meta) SetOffer(key string, o driver.CosmosOffer) driver.CosmosOffer {
	s.mu.Lock()
	defer s.mu.Unlock()

	o.UpdatedAt = s.now()
	s.offers[key] = o

	return o
}

// Offer returns the offer of a database or container key.
func (s *Meta) Offer(key string) (driver.CosmosOffer, bool) {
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

// touchContainer records a write of a container or collection.
func (s *Meta) touchContainer(table string) {
	s.mu.Lock()
	s.containerTimes[table] = s.now()
	s.mu.Unlock()
}

// forgetContainerTime drops the write time of a deleted container.
func (s *Meta) forgetContainerTime(table string) {
	s.mu.Lock()
	delete(s.containerTimes, table)
	s.mu.Unlock()
}

// ContainerUpdatedAt returns when a container or collection was last created
// or replaced.
func (s *Meta) ContainerUpdatedAt(table string) time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.containerTimes[table]
}

// SetContainerSettings stores a SQL container's settings, as its create and
// its replace do.
//
//nolint:gocritic // CosmosContainerSettings stays a value type in CosmosMeta.
func (s *Meta) SetContainerSettings(table string, c driver.CosmosContainerSettings) {
	s.mu.Lock()
	s.containers[table] = c
	s.containerTimes[table] = s.now()
	s.mu.Unlock()
}

// ContainerSettings returns a SQL container's settings (zero when none).
func (s *Meta) ContainerSettings(table string) driver.CosmosContainerSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.containers[table]
}

// SetMongoSettings stores a Mongo collection's settings, as its create and its
// replace do.
func (s *Meta) SetMongoSettings(table string, c driver.CosmosMongoCollectionSettings) {
	s.mu.Lock()
	s.mongo[table] = c
	s.containerTimes[table] = s.now()
	s.mu.Unlock()
}

// MongoSettings returns a Mongo collection's settings.
func (s *Meta) MongoSettings(table string) (driver.CosmosMongoCollectionSettings, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	c, ok := s.mongo[table]

	return c, ok
}

// DeleteContainer forgets everything recorded for one container or
// collection: settings, write time, offer and scripts.
func (s *Meta) DeleteContainer(table string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.containers, table)
	delete(s.mongo, table)
	delete(s.scripts, table)
	delete(s.offers, table)
	delete(s.containerTimes, table)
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
	dropPrefixed(s.containerTimes, prefix)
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
	Databases []string `json:"databases,omitempty"`
	// DatabaseTimes and ContainerTimes are the last write times (_ts).
	DatabaseTimes  map[string]time.Time                              `json:"databaseTimes,omitempty"`
	ContainerTimes map[string]time.Time                              `json:"containerTimes,omitempty"`
	Offers         map[string]driver.CosmosOffer                     `json:"offers,omitempty"`
	Containers     map[string]driver.CosmosContainerSettings         `json:"containers,omitempty"`
	Mongo          map[string]driver.CosmosMongoCollectionSettings   `json:"mongo,omitempty"`
	RoleDefs       map[string]map[string]driver.CosmosRoleDefinition `json:"roleDefinitions,omitempty"`
	RoleAssigns    map[string]map[string]driver.CosmosRoleAssignment `json:"roleAssignments,omitempty"`
	Scripts        map[string]map[string]driver.CosmosScript         `json:"scripts,omitempty"`
}

func (s *Meta) snapshot() *metaSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := &metaSnapshot{
		DatabaseTimes:  maps.Clone(s.databases),
		ContainerTimes: maps.Clone(s.containerTimes),
		Offers:         maps.Clone(s.offers),
		Containers:     maps.Clone(s.containers),
		Mongo:          maps.Clone(s.mongo),
		RoleDefs:       cloneNested(s.roleDefs),
		RoleAssigns:    cloneNested(s.roleAssigns),
		Scripts:        cloneNested(s.scripts),
	}

	for k := range s.databases {
		out.Databases = append(out.Databases, k)
	}

	sort.Strings(out.Databases)

	return out
}

func (s *Meta) restore(snap *metaSnapshot) {
	fresh := NewMeta(s.clock)

	if snap != nil {
		for _, k := range snap.Databases {
			fresh.databases[k] = snap.DatabaseTimes[k]
		}

		maps.Copy(fresh.containerTimes, snap.ContainerTimes)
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
	s.containerTimes = fresh.containerTimes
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

// maxResourceIDLen is the longest database or container id Cosmos DB accepts,
// counted in characters, not bytes.
const maxResourceIDLen = 255

// invalidResourceIDChars are the characters Cosmos DB forbids in resource ids.
// A "/" would also break the {account}/{db}/{coll} keys.
const invalidResourceIDChars = "/\\?#\t\r\n"

const invalidResourceIDMessage = `id must be at most 255 characters, must not contain /, \, ?, #, tab, CR or LF, ` +
	`and must not end with a space`

func validResourceID(id string) bool {
	return utf8.RuneCountInString(id) <= maxResourceIDLen &&
		!strings.ContainsAny(id, invalidResourceIDChars) &&
		!strings.HasSuffix(id, " ")
}

func checkID(kind, id string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, kind+" id required")
	}

	if !validResourceID(id) {
		return cerrors.New(cerrors.InvalidArgument, invalidResourceIDMessage)
	}

	return nil
}

// CheckDatabaseID refuses a missing or invalid database id.
func (*Meta) CheckDatabaseID(id string) error { return checkID("database", id) }

// CheckContainerID refuses a missing or invalid container id.
func (*Meta) CheckContainerID(id string) error { return checkID("container", id) }

// CheckResourceNames checks the id in the body of an ARM request and the name
// in its path: a client can send a valid id with an invalid name.
func (*Meta) CheckResourceNames(id, name string) error {
	if id == "" {
		return cerrors.New(cerrors.InvalidArgument, "properties.resource.id is required")
	}

	if !validResourceID(id) || !validResourceID(name) {
		return cerrors.NewReason(cerrors.InvalidArgument, reasonBadRequest, invalidResourceIDMessage)
	}

	return nil
}
