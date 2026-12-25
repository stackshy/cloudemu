package memget

import (
	"encoding/json"
	"maps"
	"sort"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

type bucket struct {
	name    string
	tags    map[string]string
	list    []string
	count   int
	inner   *inner
	objects *memstore.Store[*object]
}

type inner struct{ n int }

type object struct{ size int }

type config struct {
	limits map[string]int
	level  int
}

type item map[string]any

type Mock struct {
	buckets *memstore.Store[*bucket]
	names   *memstore.Store[string]
	values  *memstore.Store[bucket]
	items   *memstore.Store[item]
	cfg     *memstore.Cell[config]
}

func (m *Mock) Tag(name, k, v string) {
	b, ok := m.buckets.Get(name)
	if !ok {
		return
	}

	b.tags[k] = v         // want
	b.count++             // want
	delete(b.tags, "old") // want

	o, _ := b.objects.Get("key")
	o.size = 1 // want
}

func (m *Mock) Rename(name string) {
	b, _ := m.buckets.Get(name)
	b = &bucket{name: name} // rebinding the variable writes nothing shared
	b.count = 1             // b holds the new bucket from here on
	m.buckets.Set(name, b)
}

func (m *Mock) Create(name string) {
	b, ok := m.buckets.Get(name)
	if !ok {
		b = &bucket{name: name}
		b.tags = map[string]string{} // a new bucket, not stored yet
		m.buckets.Set(name, b)
	}

	b.count = 2 // want
}

func (m *Mock) Copy(name string) {
	v, _ := m.values.Get(name)
	v.count = 2 // a value store hands out a copy

	n, _ := m.names.Get(name)
	_ = n
}

func update(m *Mock, name string) {
	b, _ := m.buckets.Get(name)
	b.name = "x" // want
}

// A value store hands out a copy whose maps, slices and pointers are shared.
func (m *Mock) ValueTags(name string) {
	v, _ := m.values.Get(name)
	v.tags["k"] = "v"                      // want
	v.list[0] = "x"                        // want
	v.inner.n = 1                          // want
	maps.Copy(v.tags, map[string]string{}) // want
	v.tags = map[string]string{"k": "v"}   // replaces the copy's map

	tags := v.tags
	tags["k"] = "v" // want

	it, _ := m.items.Get(name)
	it["k"] = 1 // want
}

func (m *Mock) Sweep() {
	for _, b := range m.buckets.All() {
		b.count = 0 // want
	}

	all := m.buckets.SortedValues()
	all[0] = nil     // the slice is a fresh copy
	all[1].count = 1 // want

	sort.Slice(all, func(i, j int) bool { return all[i].name < all[j].name }) // sorts the copy

	vals := m.values.Filter(func(_ string, v bucket) bool { return v.count > 0 })
	for k, v := range vals {
		v.count = 1        // a copy
		v.tags[k] = "seen" // want
	}
}

func (m *Mock) Prune() {
	m.buckets.Filter(func(_ string, b *bucket) bool {
		b.count++ // want

		return true
	})

	_ = m.buckets.Any(func(_ string, b *bucket) bool { return b.count > 0 })

	_ = m.buckets.Any(counted) // want
}

func counted(_ string, b *bucket) bool {
	b.count++

	return true
}

func setTag(b *bucket, k, v string) { b.tags[k] = v }

func (b *bucket) touch() { b.count++ }

func (b bucket) label(k string) { b.tags[k] = "label" }

func (b bucket) bump() int {
	b.count++

	return b.count
}

func relabel(b *bucket) { setTag(b, "relabel", "yes") }

func (m *Mock) Helpers(name string) {
	b, _ := m.buckets.Get(name)
	setTag(b, "k", "v") // want
	b.touch()           // want
	_ = b.bump()        // a value receiver gets a copy
	relabel(b)          // want
	setTag(&bucket{}, "k", "v")

	v, _ := m.values.Get(name)
	v.touch()    // writes the copy's own field
	v.label("k") // want
}

func (m *Mock) lookup(name string) (*bucket, bool) { return m.buckets.Get(name) }

func (m *Mock) Getter(name string) {
	b, ok := m.lookup(name)
	if ok {
		b.count = 3 // want
	}
}

func (m *Mock) Decode(name string, data []byte) {
	b, _ := m.buckets.Get(name)
	_ = json.Unmarshal(data, &b.tags) // want
}

func (m *Mock) Config() {
	c := m.cfg.Load()
	c.level = 1       // a copy
	c.limits["x"] = 1 // want

	_ = m.cfg.Mutate(func(c *config) error {
		c.limits = map[string]int{"x": 1}

		return nil
	})
}

// Update and Mutate edit under the lock: the safe forms.
func (m *Mock) Safe(name string) {
	_, _ = m.buckets.Mutate(name, func(p **bucket) error {
		(*p).count++

		return nil
	})

	m.buckets.Update(name, func(b *bucket) *bucket {
		b.tags["k"] = "v"

		return b
	})
}

func (m *Mock) Stale(name string) int {
	b, _ := m.buckets.Get(name)
	before := b.count

	_, _ = m.buckets.Mutate(name, func(p **bucket) error {
		(*p).count = before + 1

		return nil
	})

	return b.count // want
}

func (m *Mock) Fresh(name string) int {
	b, _ := m.buckets.Get(name)

	_, _ = m.buckets.Mutate(name, func(p **bucket) error {
		(*p).count++

		return nil
	})

	b, _ = m.buckets.Get(name)

	return b.count
}

// cloneBucket only reads b: out is a copy, and out.tags gets a new map
// before it is written.
func cloneBucket(b *bucket) bucket {
	out := *b
	out.tags = make(map[string]string, len(b.tags))

	for k, v := range b.tags {
		out.tags[k] = v
	}

	return out
}

func (m *Mock) CloneEdit(name string) {
	b, _ := m.buckets.Get(name)
	c := cloneBucket(b)
	c.tags["k"] = "v" // the clone's own map

	v, _ := m.values.Get(name)
	v.tags = maps.Clone(v.tags)
	v.tags["k"] = "v" // a new map in the copy
	v.list = append(v.list, "x")
	v.list[0] = "y" // want
	m.values.Set(name, v)
}

// copyConfig takes a copy: out.limits gets a new map before it is written.
func copyConfig(in config) config {
	out := in

	if in.limits != nil {
		out.limits = make(map[string]int, len(in.limits))
		for k, v := range in.limits {
			out.limits[k] = v
		}
	}

	return out
}

// reset writes the object it is handed, but only a new map inside it.
func reset(b *bucket) {
	b.tags = map[string]string{}
	b.tags["k"] = "v"
}

func (m *Mock) Handed(name string) {
	_ = copyConfig(m.cfg.Load())

	c := m.cfg.Load()
	_ = copyConfig(c)

	v, _ := m.values.Get(name)
	reset(&v) // the copy gets a new map

	b, _ := m.buckets.Get(name)
	reset(b) // want
}
