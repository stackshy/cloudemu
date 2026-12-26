// archguard:path server/gcp/clouddns/handler.go
package clouddns

import (
	"github.com/stackshy/cloudemu/v2/features/chaos"     // want
	"github.com/stackshy/cloudemu/v2/features/chaos/sub" // want
	"github.com/stackshy/cloudemu/v2/features/inject"    // want
	"github.com/stackshy/cloudemu/v2/features/metrics"   // want
	"github.com/stackshy/cloudemu/v2/features/ratelimit" // want
	"github.com/stackshy/cloudemu/v2/features/recorder"  // want
	"github.com/stackshy/cloudemu/v2/features/topology"
	"github.com/stackshy/cloudemu/v2/services/dns/driver"
)

type Handler struct {
	faults *chaos.Engine
	errs   *inject.Injector
	calls  *recorder.Recorder
	counts *metrics.Collector
	limit  *ratelimit.Limiter
	more   sub.Thing
	topo   *topology.Engine
	dns    driver.DNS
}
