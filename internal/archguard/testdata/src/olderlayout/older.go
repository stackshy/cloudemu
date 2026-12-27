// archguard:path providers/aws/fixture/snapshot.go
package olderlayout

import "log"

// readV1 converts a file from an older build. // want
func readV1() {}

func restore() {
	// A snapshot of an older version may hold a longer id. // want
	// The field predates format 6, so fill it in. // want
	// A snapshot taken before Region was tracked has none. // want
	// Entries recorded before the field existed read as an update. // want
	log.Print("snapshot written before tags were stored") // want
}

// Mock keeps state.
type Mock struct{}

// Restore reads the layout this build writes.
func (*Mock) Restore() {}

// current reads only this format.
func current() {}
