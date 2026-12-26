package firestore

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
)

const (
	verbExport = "exportDocuments"
	verbImport = "importDocuments"

	gcsScheme            = "gs://"
	exportMetadataSuffix = ".overall_export_metadata"
	exportOutputObject   = "/all_namespaces/all_kinds/output-0"
	exportTimeLayout     = "2006-01-02T15:04:05_00000"

	adminTypePrefix = "type.googleapis.com/google.firestore.admin.v1."
	stateSuccessful = "SUCCESSFUL"
)

// parseTransferPath recognizes projects/{p}/databases/{db}:exportDocuments and
// :importDocuments.
func parseTransferPath(urlPath string) (p adminPath, verb string, ok bool) {
	verb, base, found := splitActionSuffix(urlPath)
	if !found || (verb != verbExport && verb != verbImport) {
		return adminPath{}, "", false
	}

	p, ok = parseAdminPath(base)

	return p, verb, ok && p.isDatabase
}

type transferRequest struct {
	CollectionIDs   []string `json:"collectionIds"`
	OutputURIPrefix string   `json:"outputUriPrefix"`
	InputURIPrefix  string   `json:"inputUriPrefix"`
}

// exportedDocument is one document in an export, named relative to the
// documents root so it can be imported into another database.
type exportedDocument struct {
	Path   string           `json:"path"`
	Fields map[string]value `json:"fields,omitempty"`
}

// serveTransfer handles export and import, both long-running operations that
// complete immediately.
func (h *AdminHandler) serveTransfer(w http.ResponseWriter, r *http.Request, p *adminPath, verb string) {
	if r.Method != http.MethodPost {
		gcprest.WriteError(w, http.StatusMethodNotAllowed, "methodNotAllowed", "method not allowed")
		return
	}

	if h.data == nil || h.objects == nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.Unimplemented, "export and import need a Cloud Storage backend"))
		return
	}

	if !h.databaseExists(p.project, p.database) {
		gcprest.WriteCErr(w, cerrors.Newf(cerrors.NotFound, "database %q not found", p.database))
		return
	}

	var req transferRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	run := h.exportDocuments
	if verb == verbImport {
		run = h.importDocuments
	}

	response, metadata, err := run(r.Context(), p, &req)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	h.writeDoneOperationMeta(w, p.project, p.database, response, metadata)
}

// splitGCSPrefix splits gs://bucket/path into its bucket and object prefix.
func splitGCSPrefix(uri, field string) (bucket, prefix string, err error) {
	rest, ok := strings.CutPrefix(uri, gcsScheme)
	bucket, prefix, _ = strings.Cut(rest, "/")

	if !ok || bucket == "" {
		return "", "", cerrors.Newf(cerrors.InvalidArgument, "%s must be of the form gs://BUCKET_NAME[/PATH]", field)
	}

	return bucket, strings.TrimSuffix(prefix, "/"), nil
}

func (h *AdminHandler) exportDocuments(
	ctx context.Context, p *adminPath, req *transferRequest,
) (response, metadata map[string]any, err error) {
	bucket, prefix, err := splitGCSPrefix(req.OutputURIPrefix, "outputUriPrefix")
	if err != nil {
		return nil, nil, err
	}

	start := h.data.clock.Now().UTC()
	if prefix == "" {
		prefix = start.Format(exportTimeLayout)
	}

	docs, err := h.data.exportedDocuments(ctx, p, req.CollectionIDs)
	if err != nil {
		return nil, nil, err
	}

	payload, err := json.Marshal(docs)
	if err != nil {
		return nil, nil, err
	}

	name := prefix[strings.LastIndex(prefix, "/")+1:]
	objects := map[string][]byte{
		prefix + exportOutputObject:                payload,
		prefix + "/" + name + exportMetadataSuffix: []byte("{}"),
	}

	for key, data := range objects {
		if err := h.objects.PutObject(ctx, bucket, key, data, contentTypeJSON, nil); err != nil {
			return nil, nil, err
		}
	}

	uri := gcsScheme + bucket + "/" + prefix
	response = map[string]any{keyType: adminTypePrefix + "ExportDocumentsResponse", "outputUriPrefix": uri}
	metadata = transferMetadata("ExportDocumentsMetadata", "outputUriPrefix", uri, req.CollectionIDs, start)

	return response, metadata, nil
}

func (h *AdminHandler) importDocuments(
	ctx context.Context, p *adminPath, req *transferRequest,
) (response, metadata map[string]any, err error) {
	bucket, prefix, err := splitGCSPrefix(req.InputURIPrefix, "inputUriPrefix")
	if err != nil {
		return nil, nil, err
	}

	start := h.data.clock.Now().UTC()

	obj, err := h.objects.GetObject(ctx, bucket, prefix+exportOutputObject)
	if err != nil {
		return nil, nil, cerrors.Newf(cerrors.NotFound, "no export found at %s", req.InputURIPrefix)
	}

	var docs []exportedDocument
	if err := json.Unmarshal(obj.Data, &docs); err != nil {
		return nil, nil, cerrors.Newf(cerrors.InvalidArgument, "%s is not a readable export", req.InputURIPrefix)
	}

	if err := h.data.importDocuments(ctx, p, docs, req.CollectionIDs); err != nil {
		return nil, nil, err
	}

	response = map[string]any{keyType: "type.googleapis.com/google.protobuf.Empty"}
	metadata = transferMetadata("ImportDocumentsMetadata", "inputUriPrefix", req.InputURIPrefix, req.CollectionIDs, start)

	return response, metadata, nil
}

func transferMetadata(kind, uriField, uri string, collections []string, start time.Time) map[string]any {
	stamp := start.Format(time.RFC3339Nano)

	out := map[string]any{
		keyType:          adminTypePrefix + kind,
		uriField:         uri,
		"operationState": stateSuccessful,
		"startTime":      stamp,
		"endTime":        stamp,
	}

	if len(collections) > 0 {
		out["collectionIds"] = collections
	}

	return out
}

func wantCollection(ids []string, collection string) bool {
	return len(ids) == 0 || slices.Contains(ids, lastPathSegment(collection))
}

// exportedDocuments collects the documents of a database, limited to the given
// collection ids when any are named.
func (h *Handler) exportedDocuments(ctx context.Context, p *adminPath, ids []string) ([]exportedDocument, error) {
	tables, err := h.db.ListTables(ctx)
	if err != nil {
		return nil, err
	}

	sort.Strings(tables)

	prefix := firestorePath{project: p.project, database: p.database}.namespacePrefix()
	docs := []exportedDocument{}

	for _, table := range tables {
		collection, ok := strings.CutPrefix(table, prefix)
		if !ok || !wantCollection(ids, collection) {
			continue
		}

		items, err := h.scanCollectionItems(ctx, table)
		if err != nil {
			return nil, err
		}

		for _, item := range items {
			id, _ := item[fieldID].(string)
			docs = append(docs, exportedDocument{Path: joinPath(collection, id), Fields: mapToFields(item)})
		}
	}

	return docs, nil
}

// importDocuments writes exported documents into a database, overwriting any
// with the same name.
func (h *Handler) importDocuments(ctx context.Context, p *adminPath, docs []exportedDocument, ids []string) error {
	h.commitMu.Lock()
	defer h.commitMu.Unlock()

	now := h.commitTime()
	overlay := map[string]*stagedWrite{}

	var order []string

	for i := range docs {
		collection, id := splitCollectionSegments(strings.Split(docs[i].Path, "/"))
		if id == "" || !wantCollection(ids, collection) {
			continue
		}

		target := firestorePath{project: p.project, database: p.database, collection: collection}

		existing, _, err := h.stagedExisting(ctx, overlay, target.tableKey(), id)
		if err != nil {
			return err
		}

		item := fieldsToMap(docs[i].Fields)
		item[fieldID] = id
		stampTimes(item, existing, now)

		order = trackStaged(order, overlay, &stagedWrite{table: target.tableKey(), id: id, item: item})
	}

	return h.applyStaged(ctx, order, overlay)
}
