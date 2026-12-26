// archguard:path server/gcp/clouddns/handler.go
package clouddns

import (
	"github.com/stackshy/cloudemu/v2/features/chaos"     // want
	"github.com/stackshy/cloudemu/v2/features/chaos/sub" // want
	"github.com/stackshy/cloudemu/v2/features/topology"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

type Handler struct {
	faults *chaos.Engine
	more   sub.Thing
	topo   *topology.Engine
	dns    driver.DNS
}
