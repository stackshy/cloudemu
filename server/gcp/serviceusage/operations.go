package serviceusage

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	"github.com/stackshy/cloudemu/v2/services/serviceusage/driver"
)

const (
	apiPrefix  = "/v1/"
	typePrefix = "type.googleapis.com/google.api.serviceusage.v1."
)

// OperationsHandler serves the polls of Service Usage operations. It reads the
// records the provider keeps.
type OperationsHandler struct{ ops opdriver.Operations }

// NewOperations returns the Service Usage operations handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler { return &OperationsHandler{ops: ops} }

// claims accepts the operation names Service Usage hands out.
func (*OperationsHandler) claims(r *http.Request) bool {
	name := strings.TrimPrefix(r.URL.Path, apiPrefix)

	return r.Method == http.MethodGet && (name == driver.NoopOperation ||
		strings.HasPrefix(name, driver.OperationPrefix) || strings.HasPrefix(name, driver.BatchOperationPrefix))
}

// Routes declares the operations, which share their path with other services.
func (h *OperationsHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{sharedpath.RootOperations().Choose(serviceLabel, h.claims)})
}

// ServeHTTP answers a poll with the recorded operation, or 404 for a name
// that has none.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, apiPrefix)
	if name == driver.NoopOperation {
		gcprest.WriteJSON(w, http.StatusOK, gcprest.LongRunning(&opdriver.Operation{Name: name}, gcprest.EmptyAny(), nil))
		return
	}

	op, err := opdriver.ServiceOperation(r.Context(), h.ops, driver.OperationService, name)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	var out driver.Change
	if err := json.Unmarshal(op.Result, &out); err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, renderOperation(op, op.Type, &out))
}

// writeOperation answers a finished change with the operation it recorded, or
// with the no-op operation when it changed nothing.
func writeOperation(w http.ResponseWriter, r *http.Request, verb string, out *driver.Change, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	op, recorded := opdriver.SlotFrom(r.Context()).Operation()
	if !recorded {
		op.Name = driver.NoopOperation
	}

	gcprest.WriteJSON(w, http.StatusOK, renderOperation(&op, verb, out))
}

func renderOperation(op *opdriver.Operation, verb string, out *driver.Change) map[string]any {
	services := toServices(out.Services)
	names := make([]string, 0, len(services))

	for i := range services {
		names = append(names, services[i].Name)
	}

	var response json.RawMessage

	switch verb {
	case driver.OperationBatchEnable:
		response = gcprest.AnyOrNil(servicesJSON{Services: services}, typePrefix+"BatchEnableServicesResponse")
	case driver.OperationDisable:
		response = gcprest.AnyOrNil(changedService{services[0]}, typePrefix+"DisableServiceResponse")
	default:
		response = gcprest.AnyOrNil(changedService{services[0]}, typePrefix+"EnableServiceResponse")
	}

	return gcprest.LongRunning(op, response, gcprest.AnyOrNil(operationMetadata{ResourceNames: names}, typePrefix+"OperationMetadata"))
}

type changedService struct {
	Service serviceJSON `json:"service"`
}

type operationMetadata struct {
	ResourceNames []string `json:"resourceNames"`
}
