package cosmosdb

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	cosmosprov "github.com/stackshy/cloudemu/v2/providers/azure/cosmosdb"
	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// containerAttrs holds the Cosmos-only container properties the generic
// database driver has no concept of (default TTL, unique key policy),
// mirroring how offers.go tracks provisioned throughput out-of-band. Keyed by
// the qualified table name (see qualify), so it shares the container's
// database-scoped namespace.
type containerAttrs struct {
	// defaultTTL is ContainerProperties.DefaultTimeToLive. nil means TTL is
	// disabled for the container (the real default): item-level "ttl" values
	// are then inert, matching real Cosmos.
	defaultTTL *int32
	uniqueKeys []uniqueKeyDef
	// indexingPolicy is ContainerProperties.IndexingPolicy, kept verbatim so it
	// round-trips on a container read/list (the generic driver has no indexing
	// concept, same as TTL and unique keys). nil when none was declared.
	indexingPolicy map[string]any
}

// attrsStore reads and writes containerAttrs through the provider's resource
// store (so they are part of the snapshot) and keeps the per-item TTL
// bookkeeping needed to honor them (expiry is computed at write time from the
// container's default and any item-level "ttl" override, since the wire layer
// (unlike the generic driver) has no absolute-timestamp TTL attribute to reuse:
// Cosmos TTL is seconds-since-last-write, not an absolute epoch).
type attrsStore struct {
	meta dbdriver.CosmosMeta

	mu sync.RWMutex
	// expiry maps an item identity (table|partitionValue|id) to its computed
	// expiry time. An item absent here never expires.
	expiry map[string]time.Time
	// clock computes expiry at write time and evaluates it at read time, so a
	// FakeClock injected into the provider drives container-TTL deterministically
	// rather than the wall clock.
	clock config.Clock
}

func newAttrsStore(clock config.Clock, meta dbdriver.CosmosMeta) *attrsStore {
	return &attrsStore{meta: meta, expiry: make(map[string]time.Time), clock: clock}
}

func (s *attrsStore) set(table string, ttl *int32, uk *uniqueKeyPolicy, indexing map[string]any) {
	settings := dbdriver.CosmosContainerSettings{DefaultTTL: ttl, IndexingPolicy: indexing}

	if uk != nil {
		for _, k := range uk.UniqueKeys {
			settings.UniqueKeys = append(settings.UniqueKeys, k.Paths)
		}
	}

	s.meta.SetContainerSettings(table, settings)
}

func (s *attrsStore) get(table string) containerAttrs {
	settings := s.meta.ContainerSettings(table)
	out := containerAttrs{defaultTTL: settings.DefaultTTL, indexingPolicy: settings.IndexingPolicy}

	for _, paths := range settings.UniqueKeys {
		out.uniqueKeys = append(out.uniqueKeys, uniqueKeyDef{Paths: paths})
	}

	return out
}

// delete removes every tracked item expiry under a container, called when the
// container (or its owning database) is deleted. Its settings are dropped
// with the rest of its provider record (see Handler.dropContainer).
func (s *attrsStore) delete(table string) {
	prefix := table + "|"

	s.mu.Lock()
	defer s.mu.Unlock()

	for k := range s.expiry {
		if strings.HasPrefix(k, prefix) {
			delete(s.expiry, k)
		}
	}
}

// itemIdentity builds the key TTL bookkeeping is stored under: stable across
// create/replace/read of the same document, scoped to its partition so two
// containers (or two partitions) never collide.
func itemIdentity(table, pkAttr string, item map[string]any, id string) string {
	if pkAttr == "" || pkAttr == idAttr {
		return table + "|" + id
	}

	return table + "|" + fmt.Sprintf("%v", item[pkAttr]) + "|" + id
}

// recordWrite computes and stores (or clears) an item's TTL expiry at
// create/replace time, from the container's defaultTTL and the item's own
// "ttl" override, matching real Cosmos precedence: an item ttl of -1 always
// wins (never expires); a positive item ttl overrides the container default;
// otherwise the container default applies (itself -1 meaning no auto-expiry).
// A container with no defaultTTL declared at all ignores item-level ttl
// entirely, since TTL is off for the container.
func (s *attrsStore) recordWrite(table string, cfg *dbdriver.TableConfig, item map[string]any) {
	attrs := s.get(table)
	if attrs.defaultTTL == nil {
		return
	}

	effective := *attrs.defaultTTL
	if v, ok := numericValue(item["ttl"]); ok {
		effective = int32(v)
	}

	id, _ := item[idAttr].(string)
	key := itemIdentity(table, cfg.PartitionKey, item, id)

	s.mu.Lock()
	defer s.mu.Unlock()

	if effective <= 0 {
		// -1 (or an invalid/absent effective value) never expires; clear any
		// expiry a previous write under this identity may have recorded.
		delete(s.expiry, key)
		return
	}

	s.expiry[key] = s.clock.Now().Add(time.Duration(effective) * time.Second)
}

// expired reports whether the item at (table, id, partition value) has
// passed its recorded TTL expiry.
func (s *attrsStore) expired(table string, cfg *dbdriver.TableConfig, item map[string]any) bool {
	id, _ := item[idAttr].(string)
	key := itemIdentity(table, cfg.PartitionKey, item, id)

	s.mu.RLock()
	exp, ok := s.expiry[key]
	s.mu.RUnlock()

	return ok && s.clock.Now().After(exp)
}

// forget removes an item's TTL bookkeeping, called on delete.
func (s *attrsStore) forget(table string, cfg *dbdriver.TableConfig, item map[string]any) {
	id, _ := item[idAttr].(string)
	key := itemIdentity(table, cfg.PartitionKey, item, id)

	s.mu.Lock()
	delete(s.expiry, key)
	s.mu.Unlock()
}
