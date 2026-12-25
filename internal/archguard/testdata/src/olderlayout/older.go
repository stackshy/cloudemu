// archguard:path providers/aws/fixture/snapshot.go
package olderlayout

import "log"

// readV1 converts a file from an older build. // want
func readV1() {}

func restore() {
	// The field predates format 6, so fill it in. // want
	log.Print("snapshot written before tags were stored") // want
}

// Mock keeps state.
type Mock struct{}

// Restore reads the layout this build writes.
func (*Mock) Restore() {}

// current reads only this format.
func current() {}
