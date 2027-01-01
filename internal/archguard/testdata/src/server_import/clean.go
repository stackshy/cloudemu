// archguard:path providers/aws/sample/clean.go
package sample

import (
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

var (
	_ errors.Code
	_ driver.Serverless
)
