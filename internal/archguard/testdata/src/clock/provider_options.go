// archguard:path providers/aws/fixture/fixture.go
package clock

import (
	"time"

	"github.com/stackshy/cloudemu/v2/config"
)

func hidden() time.Time { return config.NewOptions().Clock.Now() } // want

// New hands on the options of its caller, as the provider factories do.
func New(opts ...config.Option) *config.Options { return config.NewOptions(opts...) }
