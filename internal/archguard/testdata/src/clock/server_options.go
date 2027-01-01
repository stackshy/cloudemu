// archguard:path server/aws/fixture.go
package clock

import "github.com/stackshy/cloudemu/v2/config"

func build() *config.Options { return config.NewOptions() } // want

func assemble() *config.Options { return config.NewOptions() }
