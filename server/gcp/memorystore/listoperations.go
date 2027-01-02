package memorystore

import (
	"fmt"
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	cachedriver "github.com/stackshy/cloudemu/v2/services/cache/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

const operationsSeg = "operations"

// OperationsHandler serves GET /v1/projects/{p}/locations/{l}/operations for
// Memorystore from the shared operation records.
type OperationsHandler struct {
	ops    opdriver.Operations
	shared bool
}

// NewOperations returns the Memorystore operations-list handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler {
	return &OperationsHandler{ops: ops}
}

// SetSharedPath restricts claims to requests that name the Redis API, as the
// other services on the /operations path need.
func (h *OperationsHandler) SetSharedPath() { h.shared = true }

func (h *OperationsHandler) claims(r *http.Request) bool {
	if _, ok := operationsParent(r.URL.Path); !ok || r.Method != http.MethodGet {
		return false
	}

	return !h.shared || sharedpath.Is(r, sharedpath.Redis) || strings.Contains(r.UserAgent(), "gcloud.redis.")
}

// Routes declares the location operations collection, shared with other services.
func (h *OperationsHandler) Routes() []server.Route {
	return server.WithCodec(gcprest.OnePlatform, []server.Route{
		sharedpath.LocationOperations().Choose(sharedpath.Redis, h.claims),
	})
}

// operationsParent is the location of /v1/projects/{p}/locations/{l}/operations.
func operationsParent(urlPath string) (string, bool) {
	rest, ok := strings.CutPrefix(urlPath, pathPrefix)
	if !ok || strings.Contains(rest, ":") {
		return "", false
	}

	parts := strings.Split(rest, "/")

	const want = 4

	if len(parts) != want || parts[0] == "" || parts[1] != locationsSeg || parts[2] == "" || parts[3] != operationsSeg {
		return "", false
	}

	return "projects/" + parts[0] + "/locations/" + parts[2], true
}

// ServeHTTP lists the Memorystore operations of a location.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parent, _ := operationsParent(r.URL.Path)

	ops, err := h.ops.ListOperations(r.Context(), parent, opdriver.Filter{Service: cachedriver.RedisOperationService})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	size, err := pagination.ParseSize(r.URL.Query().Get("pageSize"))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(ops,
		func(op opdriver.Operation) []string { return []string{fmt.Sprintf("%020d", op.Seq)} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), size)
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	items := make([]map[string]any, len(page.Items))

	for i := range page.Items {
		response, metadata, renderErr := OperationRenderer{}.RenderOperationResult(&page.Items[i])
		if renderErr != nil {
			gcprest.WriteCErr(w, renderErr)
			return
		}

		items[i] = gcprest.LongRunning(&page.Items[i], response, metadata)
	}

	gcprest.WriteJSON(w, http.StatusOK, map[string]any{operationsSeg: items, "nextPageToken": page.NextPageToken})
}
