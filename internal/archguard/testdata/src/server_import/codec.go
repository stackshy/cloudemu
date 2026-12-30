// archguard:path providers/aws/sample/codec.go
package sample

import (
	"github.com/stackshy/cloudemu/v2/server"                // want
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus" // want
)

var (
	_ server.Handler
	_ k8sstatus.Entry
)
