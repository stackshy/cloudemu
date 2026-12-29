// archguard:path server/gcp/fixture/handler.go
package fixture

import opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"

type Handler struct {
	rec opdriver.Recorder // want
}

func (h *Handler) create() {
	_ = opdriver.Start{Kind: "create"} // want
	_ = opdriver.Operation{}
}
