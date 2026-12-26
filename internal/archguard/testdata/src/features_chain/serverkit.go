// archguard:path server/serverkit/faults.go
package serverkit

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/chaos"
)

func faults(clock config.Clock) config.Option { return config.WithInterceptors(chaos.New(clock)) }
