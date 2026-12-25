// archguard:path services/fixture/driver
package driver

import "sync"

type Thing struct {
	Name string
	Lock *sync.Mutex // want
}

// Unused is never stored, so its lock is fine.
type Unused struct {
	mu sync.Mutex
}
