package handlercalls

import (
	"github.com/stackshy/cloudemu/v2/server"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

type Handler struct { // want
	compute computedriver.Compute
	network *netdriver.Networking
}

// One driver package, two interfaces: one service.
type single struct {
	a computedriver.Compute
	b computedriver.Compute
}

func peek(srv *server.Server) int {
	return len(srv.Handlers()) // want
}
