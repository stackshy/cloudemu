package cosmosdb

import (
	"maps"
)

// isItemExpired reports whether the TTL of a document has passed: the default
// TTL of a SQL container, or the attribute UpdateTTL names. The caller holds
// Mock.mu or td.mu.
func (m *Mock) isItemExpired(td *tableData, item map[string]any) bool {
	now := m.opts.Clock.Now().Unix()

	if defaultTTL := m.meta.ContainerSettings(td.config.Name).DefaultTTL; defaultTTL != nil {
		if expiry, ok := documentExpiry(item, *defaultTTL); ok && now > expiry {
			return true
		}
	}

	if !td.ttlConfig.Enabled {
		return false
	}

	expiry := toUnixTimestamp(item[td.ttlConfig.AttributeName])

	return expiry > 0 && now > expiry
}

// documentExpiry returns when a document of a container with a default TTL
// expires, in Unix seconds: its last write (_ts) plus its own ttl, or plus the
// default when it has none. ok is false when it never does (a TTL of -1).
func documentExpiry(item map[string]any, defaultTTL int32) (expiry int64, ok bool) {
	written, ok := numberOf(item[timestampAttr])
	if !ok {
		return 0, false
	}

	ttl := float64(defaultTTL)
	if own, isNumber := numberOf(item["ttl"]); isNumber {
		ttl = own
	}

	return int64(written) + int64(ttl), ttl > 0
}

// read returns a copy of the live document under an item key. It deletes an
// expired one.
func (m *Mock) read(td *tableData, key string) (map[string]any, bool) {
	td.mu.RLock()
	doc, found := td.items.Get(key)
	live := found && !m.isItemExpired(td, doc)
	td.mu.RUnlock()

	if live {
		return maps.Clone(doc), true
	}

	if found {
		m.reap(td, []string{key})
	}

	return nil, false
}

// reap deletes the documents under keys that are expired.
func (m *Mock) reap(td *tableData, keys []string) {
	if len(keys) == 0 {
		return
	}

	td.mu.Lock()
	defer td.mu.Unlock()

	for _, key := range keys {
		m.reapLocked(td, key)
	}
}

// reapLocked deletes the document under key when it is expired. It looks again,
// so a document written since the caller read it stays. The caller holds td.mu.
func (m *Mock) reapLocked(td *tableData, key string) {
	doc, ok := td.items.Get(key)
	if !ok || !m.isItemExpired(td, doc) {
		return
	}

	td.items.Delete(key)
	m.recordStreamRemove(td, doc)
}
