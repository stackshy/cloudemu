package cloudsql

import (
	"encoding/json"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/gcp/sharedpath"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	operationKind = "sql#operation"
	statusDone    = "DONE"
)

// operationsList is the Cloud SQL Admin operations.list response envelope.
type operationsList struct {
	Kind  string      `json:"kind,omitempty"`
	Items []operation `json:"items,omitempty"`
}

// backupContext names the backup run an operation worked on.
type backupContext struct {
	Kind     string `json:"kind,omitempty"`
	BackupID string `json:"backupId,omitempty"`
}

// OperationsHandler serves the operations collection of a project: get and
// list. It reads the records the provider keeps.
type OperationsHandler struct {
	ops opdriver.Operations
}

// NewOperations returns the Cloud SQL operations handler over ops.
func NewOperations(ops opdriver.Operations) *OperationsHandler { return &OperationsHandler{ops: ops} }

// Matches reports whether the handler serves r.
func (h *OperationsHandler) Matches(r *http.Request) bool {
	return h.claims(r)
}

// claims accepts {prefix}{p}/operations[/{op}] on every surface of the API.
func (*OperationsHandler) claims(r *http.Request) bool {
	p, ok := parsePath(r.URL.Path)

	return ok && p.resource == resourceOperations
}

// Routes declares the operations on every surface of the API.
func (h *OperationsHandler) Routes() []server.Route {
	return sharedpath.Routes(sharedpath.SQLAdmin, h.claims,
		pathPrefix+"{project}/"+resourceOperations+"/**",
		pathPrefixBeta+"{project}/"+resourceOperations+"/**",
		pathPrefixBare+"{project}/"+resourceOperations+"/**",
	)
}

// ServeHTTP answers one operations call. An unknown operation is 404, so a
// poller sees that it is missing.
func (h *OperationsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, _ := parsePath(r.URL.Path)

	switch {
	case r.Method != http.MethodGet:
		writeMethodNotAllowed(w)
	case p.name == "":
		h.list(w, r, &p)
	default:
		h.get(w, r, &p)
	}
}

func (h *OperationsHandler) get(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	op, err := h.ops.GetOperation(r.Context(), "projects/"+p.project+"/operations/"+p.name)
	if err != nil || op.Service != rdsdriver.CloudSQLOperationService {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "operation not found: "+p.name)
		return
	}

	writeJSON(w, http.StatusOK, toOperation(op, p.project))
}

// list answers operations.list, newest first. An "instance" query parameter
// keeps only that instance's operations.
func (h *OperationsHandler) list(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	ops, err := h.ops.ListOperations(r.Context(), "projects/"+p.project,
		opdriver.Filter{Service: rdsdriver.CloudSQLOperationService})
	if err != nil {
		writeErr(w, err)
		return
	}

	instance := r.URL.Query().Get("instance")
	out := make([]operation, 0, len(ops))

	for i := range slices.Backward(ops) {
		if instance == "" || detailOf(&ops[i]).Instance == instance {
			out = append(out, toOperation(&ops[i], p.project))
		}
	}

	writeJSON(w, http.StatusOK, operationsList{Kind: "sql#operationsList", Items: out})
}

// writeOperation answers a mutation with the operation it recorded.
func writeOperation(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	writeJSON(w, http.StatusOK, operationOf(r, p))
}

// operationOf is the operation the request's provider call recorded. A
// provider built without a registry records none: the operation then has no
// name to poll.
func operationOf(r *http.Request, p *sqlPath) operation {
	op, ok := opdriver.SlotFrom(r.Context()).Operation()
	if !ok {
		return operation{Kind: operationKind, Status: statusDone, User: operationUser, TargetProject: p.project}
	}

	return toOperation(&op, p.project)
}

// toOperation renders op as a sql#operation.
func toOperation(op *opdriver.Operation, project string) operation {
	link := func(name string) string { return selfLinkBase + strings.TrimPrefix(name, "projects/") }

	out := operation{
		Kind:          operationKind,
		Name:          path.Base(op.Name),
		OperationType: op.Type,
		Status:        statusDone,
		User:          operationUser,
		InsertTime:    op.Created.UTC().Format(rfc3339Milli),
		StartTime:     op.Started.UTC().Format(rfc3339Milli),
		EndTime:       op.Ended.UTC().Format(rfc3339Milli),
		TargetID:      op.TargetID,
		TargetProject: project,
		TargetLink:    link(op.Target),
		SelfLink:      link(op.Name),
	}

	if id := detailOf(op).BackupRunID; id != "" {
		out.BackupContext = &backupContext{Kind: "sql#backupContext", BackupID: id}
	}

	return out
}

func detailOf(op *opdriver.Operation) rdsdriver.OperationDetail {
	var d rdsdriver.OperationDetail

	_ = json.Unmarshal(op.Detail, &d)

	return d
}
