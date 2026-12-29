// archguard:path config/fixture.go
package config

import "time"

type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }

func defaults() any { return RealClock{} } // want
