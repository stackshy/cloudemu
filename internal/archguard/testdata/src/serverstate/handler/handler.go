// archguard:path server/fixturecloud/handler
package handler

import (
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/stackshy/cloudemu/v2/internal/fixtureregistry"
	"github.com/stackshy/cloudemu/v2/internal/memstore"
)

// Handler keeps a lock, a store, a counter and a map it writes.
type Handler struct {
	mu      sync.RWMutex               // want
	store   *memstore.Store[*resource] // want
	served  atomic.Int64               // want
	byName  map[string]string          // want
	queue   chan string                // want
	catalog map[string]string
	reg     *fixtureregistry.Registry
}

type resource struct{ name string }

func New() *Handler {
	return &Handler{
		catalog: map[string]string{"a": "b"},
		reg:     fixtureregistry.NewRegistry(), // want
	}
}

func (h *Handler) Put(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.byName[name] = name
}

// SetCatalog configures the handler: a setter is not state.
func (h *Handler) SetCatalog(c map[string]string) { h.catalog = c }

// lockFree has no lock but a New* constructor and a method that writes.
type lockFree struct {
	seen    map[string]bool // want
	next    int             // want
	view    string          // want
	options []string
}

func NewLockFree(opts []string) *lockFree { return &lockFree{seen: map[string]bool{}, options: opts} }

func (l *lockFree) Mark(k string) {
	l.seen[k] = true
	l.next++
	l.view = k
}

// child is reachable from lockFree's holder through a field.
type parent struct{ c *child }

type child struct {
	hits int // want
}

func NewParent() *parent { return &parent{c: &child{}} }

func (c *child) Hit() { c.hits++ }

// scratch is built per call, not by a New* function: not a holder.
type scratch struct{ n int }

func (s *scratch) bump() { s.n++ }

// dto is a wire shape with no behaviour.
type dto struct {
	Name  string
	Items []string
}

func Routes(mux *http.ServeMux) func() int {
	counts := map[string]int{}
	var log []string
	total := 0

	mux.HandleFunc("/x", func(w http.ResponseWriter, r *http.Request) {
		counts[r.URL.Path]++   // want
		log = append(log, "x") // want
	})

	sum := func() int { return len(counts) }
	_ = sum()

	return func() int {
		total++ // want

		return total
	}
}

func Local() int {
	m := map[string]int{}
	func() { m["a"] = 1 }()

	return m["a"]
}
