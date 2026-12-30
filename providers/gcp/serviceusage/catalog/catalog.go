// Package catalog is the static list of the public Google APIs a project can
// enable.
package catalog

import (
	_ "embed" // services.tsv is embedded.
	"sort"
	"strings"
	"sync"
)

// servicesTSV lists the APIs, one per line in name order: the host name, the
// title and, for an API CloudEmu serves, the word "served". The names and
// titles are those of the API discovery documents, plus the services that have
// none.
//
//go:embed services.tsv
var servicesTSV string

const servedMark = "served"

// API is one entry of the catalog.
type API struct {
	Name  string
	Title string
	// Served marks an API CloudEmu serves. It is enabled in a new project.
	Served bool
}

// table parses the list once.
var table = sync.OnceValue(func() []API { //nolint:gochecknoglobals // read-only lookup table
	lines := strings.Split(strings.TrimSpace(servicesTSV), "\n")
	out := make([]API, 0, len(lines))

	for _, line := range lines {
		name, rest, _ := strings.Cut(line, "\t")
		title, mark, _ := strings.Cut(rest, "\t")
		out = append(out, API{Name: name, Title: title, Served: mark == servedMark})
	}

	return out
})

// Len returns the number of APIs.
func Len() int { return len(table()) }

// At returns the API at place i, in name order.
func At(i int) API { return table()[i] }

// Find returns the place of the API called name.
func Find(name string) (i int, ok bool) {
	i = After(name) - 1

	return i, i >= 0 && table()[i].Name == name
}

// After returns the place of the first API whose name sorts after name.
func After(name string) int {
	t := table()

	return sort.Search(len(t), func(i int) bool { return t[i].Name > name })
}
