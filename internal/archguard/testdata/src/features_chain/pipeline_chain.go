// archguard:path server/pipeline.go
package server

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/features/intercept" // want
)

func chain(o *config.Options) *intercept.Chain { return intercept.New(o, "aws") }
