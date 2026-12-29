// archguard:path providers/gcp/fixture/fixture.go
package fixture

import (
	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/fixture/driver"
)

type opRec struct{ name string }

type operation struct{ done bool }

type Mock struct {
	instances *memstore.Store[*driver.Instance]
	ops       *memstore.Store[*driver.Operation] // want
	records   map[string]*opRec                  // want
	nested    map[string]map[string]operation    // want
	pending   []driver.Operation
	queuedOps map[string]int64 // want
	history   []string
}

var lroOps = map[string]*driver.Operation{} // want

var workRequests map[string]driver.WorkRequest // want

// A package variable named like a store but holding no records.
var knownOps = map[string]bool{"Get": true}
