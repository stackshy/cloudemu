package azure

import (
	"net/http"
	"net/url"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
)

// The permission letters of a SAS.
const (
	sasRead    = "r"
	sasAdd     = "a"
	sasCreate  = "c"
	sasWrite   = "w"
	sasDelete  = "d"
	sasList    = "l"
	sasUpdate  = "u"
	sasProcess = "p"
)

// The resource type letters of an account SAS.
const (
	sasTypeService   = "s"
	sasTypeContainer = "c"
	sasTypeObject    = "o"
)

// sasNeed is what a SAS has to grant for a request: one letter of any and
// every letter of all, and in an account SAS the resource type. Both empty
// means the operation needs no permission here.
type sasNeed struct {
	any, all string
	resource string
	// accountSAS marks an operation on a container or a queue itself, which a
	// service SAS never grants.
	accountSAS bool
}

// allowedBy checks the permission letters sp.
func (n sasNeed) allowedBy(sp string) error {
	if n.any != "" && !strings.ContainsAny(sp, n.any) {
		return errSASMismatch(azurestorage.ReasonAuthorizationPermissionMismatch, "permission")
	}

	for _, letter := range n.all {
		if !strings.ContainsRune(sp, letter) {
			return errSASMismatch(azurestorage.ReasonAuthorizationPermissionMismatch, "permission")
		}
	}

	return nil
}

// allowedByAccount checks the service, the resource type and the permissions
// of an account SAS.
func (n sasNeed) allowedByAccount(sas azurestorage.SAS, svc azurestorage.Service) error {
	if !strings.Contains(sas.Services(), string(svc)) {
		return errSASMismatch(azurestorage.ReasonAuthorizationServiceMismatch, "service")
	}

	if !strings.Contains(sas.ResourceTypes(), n.resource) {
		return errSASMismatch(azurestorage.ReasonAuthorizationResourceTypeMismatch, "resource type")
	}

	return n.allowedBy(sas.Permission())
}

func errSASMismatch(reason, what string) error {
	return cerrors.NewReason(cerrors.PermissionDenied, reason,
		"This request is not authorized to perform this operation using this "+what+".")
}

// neededBy returns what r needs of a SAS for service svc.
// https://learn.microsoft.com/en-us/rest/api/storageservices/create-account-sas#blob-service
func neededBy(svc azurestorage.Service, r *storageRequest) sasNeed {
	switch svc {
	case azurestorage.QueueService:
		return queueNeed(r)
	case azurestorage.TableService:
		return tableNeed(r)
	case azurestorage.BlobService:
	}

	return blobNeed(r)
}

func isRead(method string) bool { return method == http.MethodGet || method == http.MethodHead }

const (
	compList        = "list"
	compAppendBlock = "appendblock"
)

func blobNeed(r *storageRequest) sasNeed {
	container, blob := r.container()
	comp := r.q.Get("comp")
	n := sasNeed{resource: sasTypeObject}

	if blob == "" {
		n.resource = sasTypeContainer
		if container == "" {
			n.resource = sasTypeService
		}
	}

	switch {
	case isRead(r.Method) && comp == compList:
		n.any = sasList
	case blob == "":
		n.accountSAS = true
		n.any = managePermission(r.Method)
	case r.Method == http.MethodPut && comp == compAppendBlock:
		n.any = sasAdd + sasWrite
	default:
		n.any = managePermission(r.Method)
	}

	return n
}

// managePermission is the permission a read, a delete or a write needs.
func managePermission(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead:
		return sasRead
	case http.MethodDelete:
		return sasDelete
	}

	return sasCreate + sasWrite
}

func queueNeed(r *storageRequest) sasNeed {
	queue, rest := r.container()

	switch {
	case queue == "" && r.q.Get("comp") == compList:
		return sasNeed{resource: sasTypeService, any: sasList, accountSAS: true}
	case queue == "":
		return sasNeed{resource: sasTypeService, any: managePermission(r.Method), accountSAS: true}
	case rest != "":
		return sasNeed{resource: sasTypeObject, any: messagePermission(r, rest)}
	}

	// A queue SAS reads the metadata of its queue.
	return sasNeed{resource: sasTypeContainer, any: managePermission(r.Method), accountSAS: !isRead(r.Method)}
}

// messagePermission is the permission of an operation on messages, or on the
// message rest names.
func messagePermission(r *storageRequest, rest string) string {
	_, id, _ := strings.Cut(rest, "/")

	switch r.Method {
	case http.MethodGet:
		if strings.EqualFold(r.q.Get("peekonly"), "true") {
			return sasRead
		}

		return sasProcess
	case http.MethodPost:
		return sasAdd
	case http.MethodPut:
		return sasUpdate
	case http.MethodDelete:
		if id == "" { // clear messages
			return sasDelete + sasProcess
		}

		return sasProcess
	}

	return ""
}

const (
	pathTables     = "Tables"
	pathTableBatch = "$batch"
)

func tableNeed(r *storageRequest) sasNeed {
	switch {
	case r.path == "":
		return sasNeed{resource: sasTypeService, any: managePermission(r.Method), accountSAS: true}
	case r.path == pathTables || strings.HasPrefix(r.path, pathTables+"("):
		n := sasNeed{resource: sasTypeContainer, any: sasCreate + sasWrite}

		switch {
		case isRead(r.Method):
			n.any = sasList
		case r.Method == http.MethodDelete:
			n.any = sasDelete
		}

		return n
	}

	n := sasNeed{resource: sasTypeObject}

	switch {
	case isRead(r.Method):
		n.any = sasRead
	case r.Method == http.MethodPost:
		n.any = sasAdd
	case r.Method == http.MethodDelete:
		n.any = sasDelete
	case r.Header.Get("If-Match") == "":
		n.all = sasAdd + sasUpdate // insert or replace, insert or merge
	default:
		n.any = sasUpdate
	}

	return n
}

// tableOf is the table a path below the account names, "" for the table
// collection and a batch.
func tableOf(path string) string {
	name, _, _ := strings.Cut(path, "(")
	if name == pathTables || name == pathTableBatch {
		return ""
	}

	return name
}

// maxBatchBytes is the limit of the Table service for a batch.
const maxBatchBytes = 4 << 20

// batchParts returns the operations in the body of a table batch, each a
// request line with its headers. The handler refuses a body it cannot read.
func batchParts(r *storageRequest) []storageRequest {
	body, err := server.PeekBody(r.Request, maxBatchBytes)
	if err != nil {
		return nil
	}

	var parts []storageRequest

	for line := range strings.Lines(string(body)) {
		line = strings.TrimSpace(line)

		if name, value, ok := strings.Cut(line, ":"); ok && len(parts) > 0 && strings.EqualFold(name, "If-Match") {
			parts[len(parts)-1].Header.Set("If-Match", strings.TrimSpace(value))
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 3 || !strings.HasPrefix(fields[2], "HTTP/") {
			continue
		}

		u, err := url.Parse(fields[1])
		if err != nil {
			continue
		}

		path := strings.TrimPrefix(strings.TrimPrefix(u.Path, "/"), r.account+"/")
		parts = append(parts, storageRequest{
			Request: &http.Request{Method: fields[0], Header: http.Header{}}, account: r.account, path: path, q: u.Query(),
		})
	}

	return parts
}
