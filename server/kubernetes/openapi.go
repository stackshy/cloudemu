package kubernetes

import (
	"maps"
	"net/http"
	"strings"

	openapiv2 "github.com/google/gnostic-models/openapiv2"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// openAPITitle is the info.title of the OpenAPI documents.
const openAPITitle = "cloudemu-kubernetes"

// swaggerVersion is the version field of the v2 documents.
const swaggerVersion = "2.0"

// JSON keys used in more than one document or object.
const (
	keyMetadata = "metadata"
	keyPaths    = "paths"
	keyVersion  = "version"
)

// openAPIDiscovery is what the documents describe: the addressed cluster, with
// its CRDs, when the path names one, the built-in kinds otherwise.
func (h *Handler) openAPIDiscovery(r *http.Request) k8s.Discovery {
	uid, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, k8s.PathPrefix), "/")

	d, err := h.api.Discovery(r.Context(), uid)
	if err != nil {
		return k8s.BuiltinDiscovery()
	}

	return d
}

// serveOpenAPI answers the OpenAPI discovery endpoints (v2 and v3).
//
// kubectl (>=1.24) validates `apply`/`create` payloads against the server's
// OpenAPI document and PREFERS v3. For each object it looks the GVK up in the
// v3 group document; if it isn't found kubectl falls back to fetching
// /openapi/v2 as *protobuf*, which the emulator does not encode, so
// `kubectl apply` then dies with "failed to download openapi" before ever
// sending the object. `kubectl explain` finds the GVK through the operations of
// the kind's paths, then prints its schema.
//
// So the v3 group documents list every served kind with its paths and a
// permissive schema (type: object, additionalProperties: true) carrying the
// x-kubernetes-group-version-kind extension kubectl matches on. The GVK is
// therefore always found, kubectl stays on the JSON v3 path, and validation
// accepts any well-formed object without the emulator asserting (and risking
// mis-asserting) API shapes below the top-level fields.
//
// The documents are served both at /k8s/<uid>/openapi/... and at the bare
// /openapi/... path. The v3 root's serverRelativeURLs keep the /k8s/<uid>
// prefix it was asked under, because client-go requests them from the host
// root: the follow-ups then still name the cluster, which the authenticate
// stage needs.
//
// Returns false when the path is not an OpenAPI request.
func (h *Handler) serveOpenAPI(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}

	path := strings.TrimSuffix(r.URL.Path, "/")
	prefix := ""
	// Strip a possible /k8s/<uid> prefix so both prefixed and bare requests
	// resolve here.
	if strings.HasPrefix(path, k8s.PathPrefix) {
		if i := strings.Index(path, "/openapi/"); i >= 0 {
			prefix, path = path[:i], path[i:]
		}
	}

	switch {
	case path == "/openapi/v3":
		d := h.openAPIDiscovery(r)
		k8sstatus.WriteJSON(w, http.StatusOK, openAPIV3Root(prefix, &d))

		return true
	case strings.HasPrefix(path, "/openapi/v3/"):
		d := h.openAPIDiscovery(r)
		group, version, _ := groupVersionPath(strings.TrimPrefix(path, "/openapi/v3"))
		k8sstatus.WriteJSON(w, http.StatusOK, openAPIV3Doc(group, version, servedResources(&d, group, version)))

		return true
	case path == "/openapi/v2":
		serveOpenAPIV2(w, r, h.openAPIDiscovery(r).Version.GitVersion)

		return true
	}

	return false
}

// serveOpenAPIV2 serves the Swagger 2.0 document. kubectl's legacy validator
// (the v3 fallback) requests it as protobuf and reads the raw bytes, so we
// return a protobuf-encoded document for a protobuf Accept and JSON otherwise.
//
// The Content-Type for the protobuf form is deliberately application/octet-
// stream, NOT the canonical application/com.github.proto-openapi.spec.v2@v1.0
// +protobuf: Go's mime.ParseMediaType (which client-go runs over the response
// header) rejects the '@', failing the whole download. The consumer reads the
// body as raw bytes and proto-unmarshals it, so the octet-stream type is
// harmless and keeps the parser happy.
func serveOpenAPIV2(w http.ResponseWriter, r *http.Request, version string) {
	if strings.Contains(r.Header.Get("Accept"), "protobuf") {
		doc := &openapiv2.Document{
			Swagger:     swaggerVersion,
			Info:        &openapiv2.Info{Title: openAPITitle, Version: version},
			Paths:       &openapiv2.Paths{},
			Definitions: &openapiv2.Definitions{},
		}

		b, err := proto.Marshal(doc)
		if err != nil {
			k8sstatus.WriteError(w, cerrors.New(cerrors.Internal, "k8s api: encode openapi: "+err.Error()))

			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)

		return
	}

	// helm and older tooling probe v2 as JSON; a minimal but valid Swagger 2.0
	// envelope with no definitions means "nothing to contradict".
	k8sstatus.WriteJSON(w, http.StatusOK, swaggerEnvelope{
		Swagger:     swaggerVersion,
		Info:        &openapiv2.Info{Title: openAPITitle, Version: version},
		Paths:       map[string]any{},
		Definitions: map[string]any{},
	})
}

// swaggerEnvelope is the minimal Swagger 2.0 document served as JSON.
type swaggerEnvelope struct {
	Swagger     string          `json:"swagger"`
	Info        *openapiv2.Info `json:"info"`
	Paths       map[string]any  `json:"paths"`
	Definitions map[string]any  `json:"definitions"`
}

// openAPIV3Root lists a document URL per served group-version, under prefix
// (the cluster's /k8s/<uid>, or "" for the bare path). kubectl fetches the one
// matching the object it is validating.
func openAPIV3Root(prefix string, d *k8s.Discovery) map[string]any {
	paths := map[string]any{}

	for _, g := range d.Groups {
		for _, v := range g.Versions {
			p := groupVersionRoot(g.Name, v.Version)
			paths[p] = groupV3Ref(prefix, p)
		}
	}

	return map[string]any{keyPaths: paths}
}

// groupVersionRoot is the path of a group-version, without a leading slash.
func groupVersionRoot(group, version string) string {
	if group == "" {
		return pathSegAPI + "/" + version
	}

	return pathSegAPIs + "/" + group + "/" + version
}

func groupV3Ref(prefix, p string) map[string]any {
	// A static hash is fine: the answers carry no cache headers, so a client
	// fetches a document again even when a CRD has changed it.
	return map[string]any{"serverRelativeURL": prefix + "/openapi/v3/" + p + "?hash=cloudemu"}
}

// extensionGVK is the OpenAPI extension that names the kind of an operation or
// a schema.
const extensionGVK = "x-kubernetes-group-version-kind"

// openAPIV3Doc builds the OpenAPI v3 document of a group-version: the paths
// and a permissive schema of each kind in resources.
func openAPIV3Doc(group, version string, resources []k8s.APIResource) map[string]any {
	paths, schemas := map[string]any{}, map[string]any{}

	for i := range resources {
		res := &resources[i]
		// A subresource (deployments/scale) shares its parent's kind or has one
		// that is not of this group; kubectl neither validates nor explains it.
		if strings.Contains(res.Name, "/") {
			continue
		}

		gvk := schema.GroupVersionKind{Group: group, Version: version, Kind: res.Kind}
		schemas[schemaKey(group, version, res.Kind)] = kindSchema(gvk)

		maps.Copy(paths, resourcePaths(gvk, res))
	}

	return map[string]any{
		"openapi":    "3.0.0",
		"info":       map[string]any{"title": openAPITitle, keyVersion: version},
		keyPaths:     paths,
		"components": map[string]any{"schemas": schemas},
	}
}

// resourcePaths are the path items of a resource, its collection and its
// {name} path, with an operation per verb it serves. A path without a verb is
// left out; watch is a list with a query parameter.
func resourcePaths(gvk schema.GroupVersionKind, res *k8s.APIResource) map[string]any {
	collectionPath := "/" + groupVersionRoot(gvk.Group, gvk.Version) + "/"

	var params []any

	if res.Namespaced {
		collectionPath += namespacesSegment + "/{namespace}/"

		params = append(params, pathParameter("namespace"))
	}

	collectionPath += res.Name
	collection, item := map[string]any{}, map[string]any{}

	for _, verb := range res.Verbs {
		switch method, named := verbMethod(verb); {
		case method == "":
		case named:
			item[method] = kindOperation(gvk)
		default:
			collection[method] = kindOperation(gvk)
		}
	}

	out := map[string]any{}

	if len(collection) > 0 {
		if len(params) > 0 {
			collection["parameters"] = params
		}

		out[collectionPath] = collection
	}

	if len(item) > 0 {
		item["parameters"] = append([]any{pathParameter("name")}, params...)
		out[collectionPath+"/{name}"] = item
	}

	return out
}

// verbMethod is the HTTP method of a verb, and whether its path names one
// object. The method is empty for a verb without a path of its own.
//
//nolint:goconst // OpenAPI keywords
func verbMethod(verb string) (method string, named bool) {
	switch verb {
	case k8s.VerbList:
		return "get", false
	case k8s.VerbCreate:
		return "post", false
	case k8s.VerbDeleteCollection:
		return "delete", false
	case k8s.VerbGet:
		return "get", true
	case k8s.VerbUpdate:
		return "put", true
	case k8s.VerbPatch:
		return "patch", true
	case k8s.VerbDelete:
		return "delete", true
	}

	return "", false
}

//nolint:goconst // OpenAPI keywords
func pathParameter(name string) map[string]any {
	return map[string]any{"name": name, "in": "path", "required": true, "schema": map[string]any{"type": "string"}}
}

//nolint:goconst // OpenAPI keywords
func kindOperation(gvk schema.GroupVersionKind) map[string]any {
	return map[string]any{
		extensionGVK: gvkExtension(gvk),
		"responses":  map[string]any{"200": map[string]any{"description": "OK"}},
	}
}

//nolint:goconst // OpenAPI keywords
func gvkExtension(gvk schema.GroupVersionKind) map[string]any {
	return map[string]any{"group": gvk.Group, keyVersion: gvk.Version, "kind": gvk.Kind}
}

// kindSchema describes the top-level fields of a kind and accepts any others.
//
//nolint:goconst // OpenAPI keywords
func kindSchema(gvk schema.GroupVersionKind) map[string]any {
	docs := kindDocs(gvk)
	properties := map[string]any{}

	for field, description := range docs {
		if field == "" {
			continue
		}

		property := map[string]any{"description": description}

		switch field {
		case "apiVersion", "kind":
			property["type"] = "string"
		case keyMetadata, "spec", "status":
			property["type"] = "object"
		}

		properties[field] = property
	}

	out := map[string]any{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": true,
		extensionGVK:           []map[string]any{gvkExtension(gvk)},
	}

	if docs[""] != "" {
		out["description"] = docs[""]
	}

	return out
}

// apiConventions is the page upstream's field descriptions link to.
const apiConventions = "https://git.k8s.io/community/contributors/devel/sig-architecture/api-conventions.md"

// kindDocs maps the top-level fields of a kind to their descriptions, and ""
// to the kind's own. A kind of k8s.io/api has upstream's; any other (a CRD's,
// OpenShift's) gets the fields the API conventions give every object.
func kindDocs(gvk schema.GroupVersionKind) map[string]string {
	docs := map[string]string{
		keyMetadata: "Standard object's metadata. More info: " + apiConventions + "#metadata",
		"spec":      "Specification of the desired behavior. More info: " + apiConventions + "#spec-and-status",
		"status":    "Most recently observed status. More info: " + apiConventions + "#spec-and-status",
	}

	if obj, err := clientgoscheme.Scheme.New(gvk); err == nil {
		if documented, ok := obj.(interface{ SwaggerDoc() map[string]string }); ok {
			docs = maps.Clone(documented.SwaggerDoc())
		}
	}

	typeMeta := metav1.TypeMeta{}.SwaggerDoc()
	for _, field := range []string{"apiVersion", "kind"} {
		docs[field] = typeMeta[field]
	}

	return docs
}

func schemaKey(group, version, kind string) string {
	if group == "" {
		return "io.k8s.api.core." + version + "." + kind
	}

	return "io.k8s.api." + group + "." + version + "." + kind
}
