package opensearch

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/stackshy/cloudemu/v2/services/opensearch/searchengine"
)

// catColumn is a column of GET /_cat/indices.
type catColumn struct {
	name    string
	aliases []string
	number  bool
	// value returns the cell, and sort what it sorts by when that is a number.
	value func(row *searchengine.CatIndex) string
	sort  func(row *searchengine.CatIndex) int64
}

// catColumns lists the columns in display order. rawBytes prints sizes as
// plain byte counts.
func catColumns(rawBytes bool) []catColumn {
	number := func(name string, get func(*searchengine.CatIndex) int64, aliases ...string) catColumn {
		return catColumn{
			name: name, aliases: aliases, number: true, sort: get,
			value: func(r *searchengine.CatIndex) string { return strconv.FormatInt(get(r), 10) },
		}
	}

	size := func(name string, get func(*searchengine.CatIndex) int64, aliases ...string) catColumn {
		c := number(name, get, aliases...)
		if !rawBytes {
			c.value = func(r *searchengine.CatIndex) string { return byteSize(get(r)) }
		}

		return c
	}

	return []catColumn{
		{name: colHealth, aliases: []string{"h"}, value: func(r *searchengine.CatIndex) string { return r.Health }},
		{name: fieldStatus, value: func(*searchengine.CatIndex) string { return stateOpen }},
		{name: nameIndex, aliases: []string{"i", "idx"}, value: func(r *searchengine.CatIndex) string { return r.Index }},
		{name: "uuid", aliases: []string{colUUIDAlias}, value: func(r *searchengine.CatIndex) string { return r.UUID }},
		number("pri", func(r *searchengine.CatIndex) int64 { return int64(r.Shards) }, "p", "shards.primary", "shardsPrimary"),
		number("rep", func(r *searchengine.CatIndex) int64 { return int64(r.Replicas) }, "r", "shards.replica", "shardsReplica"),
		number("docs.count", func(r *searchengine.CatIndex) int64 { return int64(r.Documents) }, "dc", "docsCount"),
		number("docs.deleted", func(*searchengine.CatIndex) int64 { return 0 }, "dd", "docsDeleted"),
		size("store.size", func(r *searchengine.CatIndex) int64 { return r.StoreBytes }, "ss", "storeSize"),
		size("pri.store.size", func(r *searchengine.CatIndex) int64 { return r.PrimaryBytes }),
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

func catIndices(c *call) (*reply, error) {
	rows, err := c.cluster.CatIndices(c.index)
	if err != nil {
		return nil, err
	}

	cols := catColumns(c.query.Has("bytes"))

	if serr := sortCat(rows, cols, c.query.Get("s")); serr != nil {
		return nil, serr
	}

	shown, names, err := selectColumns(cols, c.query.Get("h"))
	if err != nil {
		return nil, err
	}

	cells := make([][]string, len(rows))

	for i := range rows {
		for _, col := range shown {
			cells[i] = append(cells[i], col.value(&rows[i]))
		}
	}

	if c.query.Get("format") != formatJSON {
		return &reply{status: 200, text: catText(cells, shown, names, c.flag("v"))}, nil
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
			return nil, nil, searchengine.Unsupported("the _cat/indices column [%s]", name)
		}

		shown = append(shown, col)
		names = append(names, name)
	}

	return shown, names, nil
}

// sortCat applies the s parameter, "column[:asc|:desc],...".
func sortCat(rows []searchengine.CatIndex, cols []catColumn, s string) error {
	if s == "" {
		return nil
	}

	type key struct {
		col  *catColumn
		desc bool
	}

	var keys []key

	for part := range strings.SplitSeq(s, ",") {
		name, order, _ := strings.Cut(part, ":")

		col := findColumn(cols, name)
		if col == nil {
			return searchengine.Unsupported("sorting _cat/indices by [%s]", name)
		}

		keys = append(keys, key{col: col, desc: order == orderDesc})
	}

	slices.SortStableFunc(rows, func(a, b searchengine.CatIndex) int {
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

	return nil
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
