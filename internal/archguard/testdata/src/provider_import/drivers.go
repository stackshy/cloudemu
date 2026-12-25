// archguard:path server/aws/drivers.go
package aws

import (
	awsprovider "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/aws/ec2" // want
	"github.com/stackshy/cloudemu/v2/providers/gcp"     // want
)

func DriversFrom(p *awsprovider.Provider) any { return p }

func reserved(x any) bool {
	_, ok := x.(*awsprovider.Provider) // want

	return ok && ec2.Name != "" && gcp.Name != ""
}
