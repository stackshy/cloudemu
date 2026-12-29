// Package itemindex pages the items of a database table in key order. A
// table keeps its items in one memstore.Store with an ordered view for the
// table and for each secondary index, so a Query or Scan page starts at its
// first item and reads only the items of the page.
package itemindex

import (
	"maps"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/services/database/driver"
)

// defaultLimit is the page size of a Query or Scan without a Limit.
const defaultLimit = 100

// viewSep ends the view name in a page token.
const viewSep = "\x00"

// View is one order of a table's items: the table itself (Name "") or a
// secondary index.
type View struct {
	Name string
	// Fields are the attributes the view orders by: its partition and sort
	// key, then for a secondary index the table's keys, so items equal on the
	// index keys list in table order. An empty name is a key the view does
	// not define.
	Fields []string
	// Sparse leaves out the items without the first field, as a global
	// secondary index does.
	Sparse bool
}

// Table is the view of a table in key order.
func Table(cfg *driver.TableConfig) View {
	return View{Fields: []string{cfg.PartitionKey, cfg.SortKey}}
}

// Global is the view of a global secondary index.
func Global(cfg *driver.TableConfig, g *driver.GSIConfig) View {
	return View{Name: g.Name, Fields: []string{g.PartitionKey, g.SortKey, cfg.PartitionKey, cfg.SortKey}, Sparse: true}
}

// Views returns the views of a table: the table first, then its global and
// local secondary indexes.
func Views(cfg *driver.TableConfig) []View {
	views := make([]View, 0, 1+len(cfg.GSIs)+len(cfg.LSIs))
	views = append(views, Table(cfg))

	for i := range cfg.GSIs {
		views = append(views, Global(cfg, &cfg.GSIs[i]))
	}

	for _, l := range cfg.LSIs {
		views = append(views, View{Name: l.Name, Fields: []string{cfg.PartitionKey, l.SortKey, cfg.SortKey}})
	}

	return views
}

// Named returns the view of a table that a Query names, "" for the table
// itself, and false when the table has no such index.
func Named(cfg *driver.TableConfig, name string) (View, bool) {
	for _, v := range Views(cfg) {
		if v.Name == name {
			return v, true
		}
	}

	return View{}, false
}

// NewItems returns an empty item store with a view for each of views.
func NewItems[V ~map[string]any](views []View, opts ...memstore.Option) *memstore.Store[V] {
	s := memstore.New[V](opts...)
	for _, v := range views {
		Add(s, v)
	}

	return s
}

// Add gives the store of a table the view v, over the items it already holds
// and every later write.
func Add[V ~map[string]any](s *memstore.Store[V], v View) {
	s.AddView(v.Name, func(key string, item V) (string, bool) { return v.entry(key, item) })
}

// entry returns item's place in the view: the order key of the view's fields,
// then the item's key in the store, which makes it unique.
func (v View) entry(key string, item map[string]any) (string, bool) {
	if v.Sparse && !hasAll(item, v.Fields[:1]) {
		return "", false
	}

	var b []byte

	for _, f := range v.Fields {
		if f == "" {
			b = append(b, tagMissing)

			continue
		}

		b = appendKey(b, item[f])
	}

	return string(b) + key, true
}

// Page is one page to read.
type Page struct {
	View View
	// Prefix limits the page to one partition of the view: the Key of its
	// partition value. "" reads the whole view.
	Prefix string
	// StartKey is the LastEvaluatedKey of the previous page and Token its
	// NextPageToken; StartKey wins.
	StartKey map[string]any
	Token    string
	Desc     bool
	Limit    int
	// KeyFields are the attributes of LastEvaluatedKey.
	KeyFields []string
	// ItemKey returns the store key of an item from its table keys.
	ItemKey func(map[string]any) string
	// Keep selects the items the page counts. It must not change them.
	Keep func(map[string]any) bool
}

// Read reads one page of s. It visits the view's items in order and stops
// after the first item past a full page, which only tells it that another
// page follows. An item added or removed between two pages does not shift
// the second one. The items are shallow copies.
func Read[V ~map[string]any](s *memstore.Store[V], p *Page) (*driver.QueryResult, error) {
	from, err := start(s, p)
	if err != nil {
		return nil, err
	}

	limit := p.Limit
	if limit <= 0 {
		limit = defaultLimit
	}

	var (
		items []map[string]any
		last  string
		more  bool
	)

	visit := func(entry string, item V) bool {
		switch {
		case !strings.HasPrefix(entry, p.Prefix):
			return false
		case !p.Keep(item):
			return true
		case len(items) == limit:
			more = true

			return false
		}

		items, last = append(items, maps.Clone(map[string]any(item))), entry

		return true
	}

	// A caller that wants everything asks for a huge limit; read it in chunks.
	chunk := min(limit, defaultLimit) + 1

	if p.Desc {
		s.RangeViewBefore(p.View.Name, from, chunk, visit)
	} else {
		s.RangeViewFrom(p.View.Name, from, chunk, visit)
	}

	res := &driver.QueryResult{Items: items, Count: len(items)}
	if more {
		res.LastEvaluatedKey = driver.KeyAttributes(items[len(items)-1], p.KeyFields...)

		if len(p.StartKey) == 0 {
			res.NextPageToken = pagination.EncodeKey(p.View.Name + viewSep + last)
		}
	}

	return res, nil
}

// start returns the entry a page starts after (before, descending): that of
// StartKey, the one Token carries, or the edge of the prefix. A start outside
// the prefix is invalid.
func start[V ~map[string]any](s *memstore.Store[V], p *Page) (string, error) {
	if len(p.StartKey) > 0 {
		entry, ok := startEntry(s, p)
		if !ok || !strings.HasPrefix(entry, p.Prefix) {
			return "", cerrors.New(cerrors.InvalidArgument, "invalid ExclusiveStartKey")
		}

		return entry, nil
	}

	if p.Token != "" {
		after, err := pagination.DecodeKey(p.Token)
		entry, ok := strings.CutPrefix(after, p.View.Name+viewSep)

		if err != nil || !ok || entry == "" || !strings.HasPrefix(entry, p.Prefix) {
			return "", cerrors.New(cerrors.InvalidArgument, "invalid page token")
		}

		return entry, nil
	}

	if p.Desc {
		// Every entry of the prefix goes on with a tag byte, all below 0xFF.
		return p.Prefix + "\xff", nil
	}

	return p.Prefix, nil
}

// startEntry returns the entry of StartKey. A key that holds every attribute
// of the view gives it directly, so the item it names need not exist any
// more; a key with only the table keys gives the entry of the item it names.
func startEntry[V ~map[string]any](s *memstore.Store[V], p *Page) (string, bool) {
	key := p.ItemKey(p.StartKey)
	if hasAll(p.StartKey, p.View.Fields) {
		return p.View.entry(key, p.StartKey)
	}

	item, ok := s.Get(key)
	if !ok {
		return "", false
	}

	return p.View.entry(key, item)
}

// hasAll reports whether item holds every named attribute; an empty name is
// a key the view does not define.
func hasAll(item map[string]any, names []string) bool {
	for _, n := range names {
		if _, ok := item[n]; n != "" && !ok {
			return false
		}
	}

	return true
}
