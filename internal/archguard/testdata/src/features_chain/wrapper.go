// archguard:path features/chaos/wrappers_dns.go
package chaos

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/gcp/clouddns" // want
	"github.com/stackshy/cloudemu/v2/services/dns/driver"    // want
)

type chaosDNS struct {
	driver.DNS
	mock  *clouddns.Mock
	clock config.Clock
}
