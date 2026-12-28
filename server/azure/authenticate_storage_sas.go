package azure

import (
	"net/http"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/azure/tablestorage"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	tabledriver "github.com/stackshy/cloudemu/v2/services/tablestorage/driver"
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
	sasTags    = "t"
	sasFilter  = "f"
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

// neededBy returns what r needs of a SAS.
// https://learn.microsoft.com/en-us/rest/api/storageservices/create-account-sas#blob-service
func (a storageAuthenticator) neededBy(r *storageRequest) sasNeed {
	switch a.service {
	case azurestorage.QueueService:
		return queueNeed(r)
	case azurestorage.TableService:
		return tableNeed(r)
	case azurestorage.BlobService:
	}

	return blobNeed(r, a.enforce)
}

func isRead(method string) bool { return method == http.MethodGet || method == http.MethodHead }

const (
	compList        = "list"
	compAppendBlock = "appendblock"
	compACL         = "acl"
	compTags        = "tags"
	compFindBlobs   = "blobs"
	compBlockList   = "blocklist"
)

// blobNeed asks for the permissions of blob tags only with tags set.
func blobNeed(r *storageRequest, tags bool) sasNeed {
	container, blob := r.container()
	comp := r.q.Get("comp")

	if blob == "" {
		return containerNeed(r, container, comp, tags)
	}

	n := sasNeed{resource: sasTypeObject, any: managePermission(r.Method)}

	switch {
	case isRead(r.Method) && comp == compList:
		n.any = sasList
	case tags && comp == compTags:
		n.any = sasTags
	case r.Method == http.MethodPut && comp == compAppendBlock:
		n.any = sasAdd + sasWrite
	}

	return n
}

// containerNeed is what an operation on a container, or on the account when
// container is empty, needs.
func containerNeed(r *storageRequest, container, comp string, tags bool) sasNeed {
	n := sasNeed{resource: sasTypeContainer}
	if container == "" {
		n.resource = sasTypeService
	}

	switch {
	case isRead(r.Method) && comp == compList:
		n.any = sasList
	case tags && isRead(r.Method) && comp == compFindBlobs:
		n.any = sasFilter
	default:
		n.accountSAS = true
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

// batchNeed is what an operation of a table batch needs.
func batchNeed(op tabledriver.BatchOpType) sasNeed {
	n := sasNeed{resource: sasTypeObject}

	switch op {
	case tabledriver.BatchInsert:
		n.any = sasAdd
	case tabledriver.BatchDelete:
		n.any = sasDelete
	case tabledriver.BatchUpdateMerge, tabledriver.BatchUpdateReplace:
		n.any = sasUpdate
	case tabledriver.BatchUpsertMerge, tabledriver.BatchUpsertReplace:
		n.all = sasAdd + sasUpdate
	default:
		n.all = sasAdd + sasUpdate + sasDelete
	}

	return n
}

// checkBatch checks every operation of a table batch, as the handler reads it.
// A batch that cannot be read is refused here.
func (a storageAuthenticator) checkBatch(r *storageRequest, sas azurestorage.SAS, sp string) error {
	ops, table, err := tablestorage.ReadBatch(r.Request, r.account)
	if err != nil {
		return cerrors.New(cerrors.InvalidArgument, cerrors.Message(err))
	}

	if len(ops) == 0 {
		return cerrors.New(cerrors.InvalidArgument, "empty change set")
	}

	for i := range ops {
		if err := a.allows(batchNeed(ops[i].Type), table, sas, sp); err != nil {
			return err
		}

		if a.enforce && !sas.KeyRange().Contains(ops[i].PartitionKey, ops[i].RowKey) {
			return errNotAuthorized()
		}
	}

	return nil
}

// checkKeys checks that the entity r names is in the key range of a table SAS.
// The handler limits a query to the range.
func checkKeys(r *storageRequest, open azurestorage.KeyRange) error {
	if open == (azurestorage.KeyRange{}) || tableOf(r.path) == "" || tablestorage.IsQuery(r.path) {
		return nil
	}

	if pk, rk, ok := tablestorage.EntityKeys(r.Request, r.path); !ok || !open.Contains(pk, rk) {
		return errNotAuthorized()
	}

	return nil
}

// checkOverwrite refuses to replace a blob with a SAS that only creates blobs.
func (a storageAuthenticator) checkOverwrite(r *storageRequest, sp string) error {
	_, blob := r.container()
	comp := r.q.Get("comp")

	if a.accounts == nil || blob == "" || r.Method != http.MethodPut || strings.Contains(sp, sasWrite) ||
		(comp != "" && comp != compBlockList) {
		return nil
	}

	if _, err := a.accounts.HeadObject(r.Context(), r.containerKey(), blob); err != nil {
		return nil //nolint:nilerr // no blob to replace; the handler answers for a missing container
	}

	return cerrors.NewReason(cerrors.PermissionDenied, azurestorage.ReasonUnauthorizedBlobOverwrite,
		"This request is not authorized to perform blob overwrites.")
}
