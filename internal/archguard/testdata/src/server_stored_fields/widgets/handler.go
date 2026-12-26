// archguard:path server/aws/widgets
package widgets

import (
	"sync"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/server/aws/widgets/shape"
	"github.com/stackshy/cloudemu/v2/services/widgets/driver"
)

// Handler has two listed holder fields, widgets and parts. Its own fields are
// TestGuardServerState's to count.
type Handler struct {
	mu      sync.Mutex
	db      driver.Widgets
	routes  map[string]route
	widgets map[string]*widget
	parts   *memstore.Store[parts]
}

// widget is a map value of a holder field.
type widget struct {
	name string   // want
	revs []rev    // want
	link struct { // want
		up string // want
	}
	spec     driver.Spec    // want
	outline  *shape.Outline // want
	onChange func(hidden)   // want
	Tags                    // want
}

// rev is stored one level down.
type rev struct {
	id    string // want
	owner *owner // want
}

// owner refers back to widget; the walk ends.
type owner struct {
	of *widget // want
}

// Tags is stored by embedding.
type Tags struct {
	byKey map[string]string // want
}

// parts is a named type between a store and a struct.
type parts map[string]part

type part struct {
	size int // want
}

// hidden is only an argument of a stored callback.
type hidden struct {
	x int
}

// route is held by a field no debt line names.
type route struct {
	path string
}

// widgetRequest is a wire shape nothing stores.
type widgetRequest struct {
	Name string `json:"name"`
}
