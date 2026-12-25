package memstore

// defaultRangeChunk is the RangeFrom chunk size when the caller gives none.
const defaultRangeChunk = 128

// Page returns up to limit values in key order, starting after the key
// after (at the first key when after is ""), skipping those keep rejects (a
// nil keep keeps all). next is the key of the last value returned when more
// values match, so the caller passes it as after for the next page; it is ""
// on the last page, so paging needs keys that are not empty. A limit of zero
// or less returns every match. keep runs under the read lock, also for the
// first value past a full page (to learn whether one more matches), must not
// call back into the store and must not change the value it is given. The
// values are shared and read-only. The first ordered read builds the key
// index; after that a page costs O(log n) plus the keys it visits.
func (s *Store[V]) Page(after string, limit int, keep func(key string, v V) bool) (items []V, next string) {
	s.rlockIndexed()
	defer s.mu.RUnlock()

	var last string

	more := false

	s.idx.ascend(after, after != "", func(k string) bool {
		v := s.items[k]
		if keep != nil && !keep(k, v) {
			return true
		}

		if limit > 0 && len(items) == limit {
			more = true

			return false
		}

		items, last = append(items, v), k

		return true
	})

	if more {
		next = last
	}

	return items, next
}

// RangeFrom calls fn for each entry in key order, starting after the key
// after (at the first key when after is ""), until fn returns false. It
// collects at most chunk entries under the read lock (a chunk of zero or
// less means 128), calls fn for them after unlocking, and continues from
// the last key, so fn may call back into the store and an early stop reads
// at most one chunk past it. Each chunk costs O(log n + chunk). An entry
// set or deleted during the range is seen if its key is after the chunk
// being delivered. The values are shared and read-only.
func (s *Store[V]) RangeFrom(after string, chunk int, fn func(key string, v V) bool) {
	s.rangeKeys(after, chunk, fn, (*btree).ascend)
}

// RangeBefore is RangeFrom in reverse key order: it starts before the key
// before (at the last key when before is "") and walks down.
func (s *Store[V]) RangeBefore(before string, chunk int, fn func(key string, v V) bool) {
	s.rangeKeys(before, chunk, fn, (*btree).descend)
}

// rangeKeys runs RangeFrom or RangeBefore: walk is the index walk in the
// range's direction.
func (s *Store[V]) rangeKeys(from string, chunk int, fn func(key string, v V) bool,
	walk func(t *btree, from string, strict bool, fn func(key string) bool),
) {
	if chunk <= 0 {
		chunk = defaultRangeChunk
	}

	keys, vals := make([]string, 0, chunk), make([]V, 0, chunk)
	strict := from != ""

	for {
		keys, vals = keys[:0], vals[:0]

		s.rlockIndexed()
		walk(s.idx, from, strict, func(k string) bool {
			keys, vals = append(keys, k), append(vals, s.items[k])

			return len(keys) < chunk
		})
		s.mu.RUnlock()

		for i, k := range keys {
			if !fn(k, vals[i]) {
				return
			}
		}

		if len(keys) < chunk {
			return
		}

		from, strict = keys[len(keys)-1], true
	}
}

// rlockIndexed takes the read lock with the key index built. The first
// ordered read builds the index under the write lock; writers keep it in
// step from then on, and Clear and LoadSnapshot drop it.
func (s *Store[V]) rlockIndexed() {
	for {
		s.mu.RLock()

		if s.idx != nil {
			return
		}

		s.mu.RUnlock()
		s.mu.Lock()

		if s.idx == nil {
			s.idx = buildIndex(s.items)
		}

		s.mu.Unlock()
	}
}
