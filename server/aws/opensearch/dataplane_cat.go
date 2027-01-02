package opensearch

import (
	"cmp"
	"context"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/opensearch/driver"
)

// catColumn is a column of GET /_cat/indices.
type catColumn struct {
	name    string
	aliases []string
	number  bool
	// value returns the cell, and sort what it sorts by when that is a number.
	value func(row *driver.IndexStats) string
	sort  func(row *driver.IndexStats) int64
}

// catColumns lists the columns in display order. rawBytes prints sizes as
// plain byte counts.
func catColumns(rawBytes bool) []catColumn {
	number := func(name string, get func(*driver.IndexStats) int64, aliases ...string) catColumn {
		return catColumn{
			name: name, aliases: aliases, number: true, sort: get,
			value: func(r *driver.IndexStats) string { return strconv.FormatInt(get(r), 10) },
		}
	}

	size := func(name string, get func(*driver.IndexStats) int64, aliases ...string) catColumn {
		c := number(name, get, aliases...)
		if !rawBytes {
			c.value = func(r *driver.IndexStats) string { return byteSize(get(r)) }
		}

		return c
	}

	return []catColumn{
		{name: colHealth, aliases: []string{"h"}, value: func(r *driver.IndexStats) string { return r.Health }},
		{name: fieldStatus, value: func(*driver.IndexStats) string { return stateOpen }},
		{name: nameIndex, aliases: []string{"i", "idx"}, value: func(r *driver.IndexStats) string { return r.Index }},
		{name: "uuid", aliases: []string{colUUIDAlias}, value: func(r *driver.IndexStats) string { return r.UUID }},
		number("pri", func(r *driver.IndexStats) int64 { return int64(r.Shards) }, "p", "shards.primary", "shardsPrimary"),
		number("rep", func(r *driver.IndexStats) int64 { return int64(r.Replicas) }, "r", "shards.replica", "shardsReplica"),
		number("docs.count", func(r *driver.IndexStats) int64 { return int64(r.Documents) }, "dc", "docsCount"),
		number("docs.deleted", func(*driver.IndexStats) int64 { return 0 }, "dd", "docsDeleted"),
		size("store.size", func(r *driver.IndexStats) int64 { return r.StoreBytes }, "ss", "storeSize"),
		size("pri.store.size", func(r *driver.IndexStats) int64 { return r.PrimaryBytes }),
	}
}

// byteSize renders a size the way the _cat APIs do: "208b", "4.5kb".
func byteSize(n int64) string {
	const step = 1024

	if n < step {
		return strconv.FormatInt(n, 10) + "b"
	}

	v, unit := float64(n), 0
	units := []string{"b", "kb", "mb", "gb", "tb", "pb"}

	for v >= step && unit < len(units)-1 {
		v /= step
		unit++
	}

	const tenths = 10

	return strconv.FormatFloat(float64(int64(v*tenths))/tenths, 'f', -1, 64) + units[unit]
}

func findColumn(cols []catColumn, name string) *catColumn {
	for i := range cols {
		if cols[i].name == name || slices.Contains(cols[i].aliases, name) {
			return &cols[i]
		}
	}

	return nil
}

func catIndices(ctx context.Context, c *call) (*reply, error) {
	cols := catColumns(c.query.Has("bytes"))

	order, err := sortColumns(cols, c.query.Get("s"))
	if err != nil {
		return c.refuse(ctx, err)
	}

	shown, names, err := selectColumns(cols, c.query.Get("h"))
	if err != nil {
		return c.refuse(ctx, err)
	}

	rows, err := c.os.ListIndexStats(ctx, c.domain, c.indexes())
	if err != nil {
		return nil, err
	}

	sortCat(rows, order)

	cells := make([][]string, len(rows))

	for i := range rows {
		for _, col := range shown {
			cells[i] = append(cells[i], col.value(&rows[i]))
		}
	}

	if !c.wantsJSON() {
		return &reply{status: http.StatusOK, text: catText(cells, shown, names, c.flag("v"))}, nil
	}

	list := make([]map[string]string, 0, len(rows))

	for _, line := range cells {
		obj := map[string]string{}
		for i, cell := range line {
			obj[names[i]] = cell
		}

		list = append(list, obj)
	}

	return ok(list)
}

// wantsJSON reports whether a _cat table is asked for as JSON: with the format
// parameter, or without one with the Accept header.
func (c *call) wantsJSON() bool {
	if c.query.Has("format") {
		return c.query.Get("format") == formatJSON
	}

	media, _, _ := strings.Cut(c.accept, ";")

	return strings.EqualFold(strings.TrimSpace(media), contentTypeJSON)
}

// selectColumns applies the h parameter. A column is labeled the way the
// request named it.
func selectColumns(cols []catColumn, h string) (shown []*catColumn, names []string, err error) {
	if h == "" {
		for i := range cols {
			shown = append(shown, &cols[i])
			names = append(names, cols[i].name)
		}

		return shown, names, nil
	}

	for name := range strings.SplitSeq(h, ",") {
		col := findColumn(cols, name)
		if col == nil {
			return nil, nil, driver.Unsupported("the _cat/indices column [%s]", name)
		}

		shown = append(shown, col)
		names = append(names, name)
	}

	return shown, names, nil
}

// catKey is a column to sort by.
type catKey struct {
	col  *catColumn
	desc bool
}

// sortColumns reads the s parameter, "column[:asc|:desc],...".
func sortColumns(cols []catColumn, s string) ([]catKey, error) {
	if s == "" {
		return nil, nil
	}

	var keys []catKey

	for part := range strings.SplitSeq(s, ",") {
		name, order, _ := strings.Cut(part, ":")

		col := findColumn(cols, name)
		if col == nil {
			return nil, driver.Unsupported("sorting _cat/indices by [%s]", name)
		}

		keys = append(keys, catKey{col: col, desc: order == "desc"})
	}

	return keys, nil
}

func sortCat(rows []driver.IndexStats, keys []catKey) {
	slices.SortStableFunc(rows, func(a, b driver.IndexStats) int {
		for _, k := range keys {
			var n int
			if k.col.sort != nil {
				n = cmp.Compare(k.col.sort(&a), k.col.sort(&b))
			} else {
				n = cmp.Compare(k.col.value(&a), k.col.value(&b))
			}

			if k.desc {
				n = -n
			}

			if n != 0 {
				return n
			}
		}

		return 0
	})
}

// catText lays the table out in aligned columns.
func catText(cells [][]string, cols []*catColumn, names []string, header bool) string {
	if header {
		cells = slices.Insert(cells, 0, names)
	}

	width := map[int]int{}

	for _, line := range cells {
		for i, cell := range line {
			width[i] = max(width[i], len(cell))
		}
	}

	last := len(slices.Collect(maps.Keys(width))) - 1

	var b strings.Builder

	for _, line := range cells {
		for i, cell := range line {
			pad := strings.Repeat(" ", width[i]-len(cell))

			switch {
			case cols[i].number:
				b.WriteString(pad + cell)
			case i == last:
				b.WriteString(cell)
			default:
				b.WriteString(cell + pad)
			}

			if i < last {
				b.WriteByte(' ')
			}
		}

		b.WriteByte('\n')
	}

	return b.String()
}
