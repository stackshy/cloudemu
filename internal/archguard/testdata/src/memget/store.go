package memget

import "github.com/stackshy/cloudemu/v2/internal/memstore"

type bucket struct {
	name    string
	tags    map[string]string
	count   int
	objects *memstore.Store[*object]
}

type object struct{ size int }

type Mock struct {
	buckets *memstore.Store[*bucket]
	names   *memstore.Store[string]
	values  *memstore.Store[bucket]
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
	m.buckets.Set(name, b)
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
