package managedkafka

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	mkdriver "github.com/stackshy/cloudemu/v2/services/managedkafka/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const (
	// metadataAPIVersion is OperationMetadata.apiVersion.
	metadataAPIVersion = "v1"
	operationsSeg      = "operations"
)

// OperationsHandler serves GET /v1/projects/{p}/locations/{l}/operations for
// Managed Kafka, reading its records from the shared operations store.
type OperationsHandler struct {
	ops    opdriver.Operations
	shared bool
}

// NewOperations returns a Managed Kafka operations-list handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler {
	return &OperationsHandler{ops: ops}
}

// SetSharedPath restricts claims to requests carrying the Managed Kafka API
// hint, as required when multiple services share /operations.
func (h *OperationsHandler) SetSharedPath() { h.shared = true }

// claims accepts the location-scoped operations collection when standalone or
// when the request names Managed Kafka.
func (h *OperationsHandler) claims(r *http.Request) bool {
	if _, _, ok := parseOperationsRoute(r.URL.Path); !ok {
		return false
	}

	return !h.shared || sharedpath.Is(r, sharedpath.ManagedKafka)
}

// Routes declares the location operations collection, shared with other services.
func (h *OperationsHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.LocationOperations().Choose(sharedpath.ManagedKafka, h.claims),
	})
}

// ServeHTTP lists Managed Kafka operations for a project and location.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	project, location, ok := parseOperationsRoute(r.URL.Path)
	if !ok {
		gcprest.WriteCErr(w, cerrors.New(cerrors.NotFound, "unrecognized Managed Kafka path"))
		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	var ops []opdriver.Operation

	if h.ops != nil {
		var err error

		ops, err = h.ops.ListOperations(r.Context(), "projects/"+project+"/locations/"+location,
			opdriver.Filter{Service: mkdriver.OperationService})
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}
	}

	page, err := pagination.KeyedPage(ops,
		func(op opdriver.Operation) []string { return []string{fmt.Sprintf("%020d", op.Seq)} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), pageSize(r))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	// An empty page is [], not null.
	items := make([]map[string]any, 0, len(page.Items))

	for i := range page.Items {
		response, metadata, err := renderOperationResult(&page.Items[i])
		if err != nil {
			gcprest.WriteCErr(w, err)
			return
		}

		items = append(items, gcprest.LongRunning(&page.Items[i], response, metadata))
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{
		operationsSeg:    items,
		nextPageTokenKey: page.NextPageToken,
	})
}

func parseOperationsRoute(urlPath string) (project, location string, ok bool) {
	if !strings.HasPrefix(urlPath, pathPrefix) || strings.Contains(urlPath, ":") {
		return "", "", false
	}

	parts := strings.Split(strings.TrimPrefix(urlPath, "/v1/"), "/")

	const want = 5 // [projects, {p}, locations, {l}, operations]
	if len(parts) != want || parts[0] != projectsSeg || parts[2] != locationsSeg ||
		parts[4] != operationsSeg || slices.Contains(parts, "") {
		return "", "", false
	}

	return parts[1], parts[3], true
}

// RenderOperationResult implements gcprest.ResultRenderer for a poll of a
// Managed Kafka operation: the cluster as the call left it, and
// google.protobuf.Empty after a delete.
func (*Handler) RenderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	return renderOperationResult(op)
}

func renderOperationResult(op *opdriver.Operation) (response, metadata json.RawMessage, err error) {
	metadata, err = operationMetadata(&mkdriver.Operation{
		TargetName: op.Target, Type: op.Type, APIVersion: metadataAPIVersion, CreateTime: op.Created, EndTime: op.Ended,
	})
	if err != nil {
		return nil, nil, err
	}

	if op.Result == nil {
		response, err = gcprest.TypedAny(struct{}{}, emptyTypeURL)

		return response, metadata, err
	}

	var c mkdriver.Cluster

	err = json.Unmarshal(op.Result, &c)
	if err != nil {
		return nil, nil, err
	}

	response, err = gcprest.TypedAny(fromDriverCluster(&c), clusterTypeURL)

	return response, metadata, err
}
