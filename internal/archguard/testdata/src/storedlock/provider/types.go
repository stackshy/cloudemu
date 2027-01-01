// archguard:path providers/aws/fixture
package fixture

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/stackshy/cloudemu/v2/internal/memstore"
	"github.com/stackshy/cloudemu/v2/services/fixture/driver"
)

type Mock struct {
	mu       sync.RWMutex // the provider's own lock: Mock is not stored
	locked   *memstore.Store[*locked]
	nested   *memstore.Store[*nested]
	values   *memstore.Store[valued]
	handles  *memstore.Store[handle]
	shared   *memstore.Store[*driver.Thing]
	settings *memstore.Cell[settings]
	clean    *memstore.Store[*clean]
	again    *memstore.Store[*locked] // locked is reported once
	funcs    *memstore.Store[func()]  // want
}

type locked struct {
	mu   sync.Mutex // want
	tags map[string]string
}

type nested struct {
	children *memstore.Store[*clean] // a nested store locks itself
	inner    *inner
}

type inner struct {
	hits atomic.Int64 // want
	sub  []*deeper
}

type deeper struct {
	done chan struct{} // want
	next *deeper
}

type valued struct {
	onChange func(string)        // want
	cb       callback            // want
	byName   map[string]chan int // want
}

type callback func()

type handle struct {
	cancel context.CancelFunc // want
	timer  *time.Timer        // want
	ctx    context.Context    // an interface is not followed
}

type settings struct {
	once sync.Once // want
}

type clean struct {
	name string
	tags map[string]string
	at   time.Time
	data []byte
	refs map[string]*clean
	body any
	list tree
}

type tree map[string]tree
