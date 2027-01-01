package pkgstate

import (
	"crypto/rand"
	"sync"
	"sync/atomic"
	"time"
)

var hits atomic.Int64 // want

var locks sync.Map // want

var mu sync.Mutex // want

var queue = make(chan int, 4) // want

var version uint64 // want

var cache map[string]string // want

var lastSeen time.Time // want

var startedAt = sync.OnceValue(func() time.Time { return time.Now() }) // want

var key = sync.OnceValues(newKey) // want

var keyOnce sync.Once // want

var table map[string]func() time.Time

var tableOnce sync.Once

var defaults = []string{"a", "b"}

var configured string

func init() { configured = "x" }

func newKey() ([]byte, error) { return readKey() }

func readKey() ([]byte, error) {
	b := make([]byte, 16)
	_, err := rand.Read(b)

	return b, err
}

func next() uint64 { return atomic.AddUint64(&version, 1) }

func put(k, v string) { cache[k] = v }

func seen() { lastSeen = time.Time{} }

func loadKey() {
	keyOnce.Do(func() { _, _ = readKey() })
}

// A table of functions that call time.Now when used is built without
// calling it.
func lookup(name string) func() time.Time {
	tableOnce.Do(func() { table = map[string]func() time.Time{"now": func() time.Time { return time.Now() }} })

	return table[name]
}

// Reading a static table through its address writes nothing.
func first() *string { return &defaults[0] }

// A local with the name of a package variable is not the variable.
func shadow() {
	cache := map[string]string{}
	cache["k"] = "v"
}
