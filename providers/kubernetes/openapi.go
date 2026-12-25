package kubernetes

import (
	"net/http"
	"strings"

	openapiv2 "github.com/google/gnostic-models/openapiv2"
	"google.golang.org/protobuf/proto"
)

// openAPITitle is the info.title of the OpenAPI documents.
const openAPITitle = "cloudemu-kubernetes"

// serveOpenAPI answers the OpenAPI discovery endpoints (v2 and v3).
//
// kubectl (>=1.24) validates `apply`/`create` payloads against the server's
// OpenAPI document and PREFERS v3. For each object it looks the GVK up in the
// v3 group document; if it isn't found kubectl falls back to fetching
// /openapi/v2 as *protobuf*, which the emulator does not encode, so
// `kubectl apply` then dies with "failed to download openapi" before ever
// sending the object.
//
// So the v3 group documents list every served kind with a permissive schema
// (type: object, additionalProperties: true) carrying the
// x-kubernetes-group-version-kind extension kubectl matches on. The GVK is
// therefore always found, kubectl stays on the JSON v3 path, and validation
// accepts any well-formed object without the emulator asserting (and risking
// mis-asserting) field-level API shapes.
//
// The documents are identical for every cluster, so this is served
// prefix-independently: both at /k8s/<uid>/openapi/... and at the bare
// /openapi/... path. The v3 root's serverRelativeURLs keep the /k8s/<uid>
// prefix it was asked under, because client-go requests them from the host
// root: the follow-ups then still name the cluster, which the authenticate
// stage needs.
//
// Returns false when the path is not an OpenAPI request.
func serveOpenAPI(w http.ResponseWriter, r *http.Request, version string) bool {
	if r.Method != http.MethodGet {
		return false
	}

	path := strings.TrimSuffix(r.URL.Path, "/")
	prefix := ""
	// Strip a possible /k8s/<uid> prefix so both prefixed and bare requests
	// resolve here.
	if strings.HasPrefix(path, pathPrefix) {
		if i := strings.Index(path, "/openapi/"); i >= 0 {
			prefix, path = path[:i], path[i:]
		}
	}

	switch {
	case path == "/openapi/v3":
		writeJSON(w, http.StatusOK, openAPIV3Root(prefix))

		return true
	case strings.HasPrefix(path, "/openapi/v3/"):
		gvPath := strings.TrimPrefix(path, "/openapi/v3/")
		writeJSON(w, http.StatusOK, openAPIV3Doc(gvPath))

		return true
	case path == "/openapi/v2":
		serveOpenAPIV2(w, r, version)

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
			Swagger:     "2.0",
			Info:        &openapiv2.Info{Title: openAPITitle, Version: version},
			Paths:       &openapiv2.Paths{},
			Definitions: &openapiv2.Definitions{},
		}

		b, err := proto.Marshal(doc)
		if err != nil {
			writeStatus(w, http.StatusInternalServerError, "InternalError", "k8s api: encode openapi: "+err.Error())

			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)

		return
	}

	// helm and older tooling probe v2 as JSON; a minimal but valid Swagger 2.0
	// envelope with no definitions means "nothing to contradict".
	writeJSON(w, http.StatusOK, swaggerEnvelope{
		Swagger:     "2.0",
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
func openAPIV3Root(prefix string) map[string]any {
	paths := map[string]any{
		"api/v1": groupV3Ref(prefix, "api/v1"),
	}

	for _, gv := range discoveryGroupsFrom(registeredResources()) {
		for _, v := range gv.versions {
			p := "apis/" + gv.group + "/" + v
			paths[p] = groupV3Ref(prefix, p)
		}
	}

	return map[string]any{"paths": paths}
}

func groupV3Ref(prefix, p string) map[string]any {
	// A static hash is fine: the document never changes for the process, and
	// kubectl only uses the hash to cache-bust, not to validate.
	return map[string]any{"serverRelativeURL": prefix + "/openapi/v3/" + p + "?hash=cloudemu"}
}

// openAPIV3Doc builds the OpenAPI v3 document for a group-version path
// ("api/v1" or "apis/<group>/<version>"), with a permissive schema per served
// kind so kubectl resolves every GVK it validates.
func openAPIV3Doc(gvPath string) map[string]any {
	group, version := parseGVPath(gvPath)

	schemas := map[string]any{}
	for _, kind := range kindsForGroupVersion(group, version) {
		schemas[schemaKey(group, version, kind)] = map[string]any{
			"type":                 "object",
			"additionalProperties": true,
			"x-kubernetes-group-version-kind": []map[string]any{
				{"group": group, "version": version, "kind": kind},
			},
		}
	}

	return map[string]any{
		"openapi":    "3.0.0",
		"info":       map[string]any{"title": openAPITitle, "version": version},
		"paths":      map[string]any{},
		"components": map[string]any{"schemas": schemas},
	}
}

// parseGVPath turns "api/v1" into ("","v1") and "apis/<group>/<version>" into
// ("<group>","<version>").
func parseGVPath(p string) (group, version string) {
	parts := strings.Split(p, "/")

	switch {
	case len(parts) == 2 && parts[0] == pathSegAPI:
		return "", parts[1]
	case len(parts) == 3 && parts[0] == pathSegAPIs:
		return parts[1], parts[2]
	}

	return "", ""
}

// kindsForGroupVersion returns the distinct kinds the server serves in a
// group-version, reusing the same source discovery is built from so the two
// can't drift.
func kindsForGroupVersion(group, version string) []string {
	var res []apiResource

	defs := registeredResources()

	switch {
	case group == "" && version == apiVersionV1:
		res = coreResourcesFrom(defs)
	case group == apiGroupApps && version == apiVersionV1:
		res = appsResourcesFrom(defs)
	case group == apiGroupPolicy && version == apiVersionV1:
		res = policyResources()
	default:
		res = registryAPIResourcesFrom(defs, group, version)
	}

	seen := map[string]bool{}
	kinds := make([]string, 0, len(res))

	for _, r := range res {
		// Skip subresources (name contains '/', e.g. deployments/scale): they
		// share their parent's Kind and aren't separately validated.
		if strings.Contains(r.Name, "/") || seen[r.Kind] {
			continue
		}

		seen[r.Kind] = true

		kinds = append(kinds, r.Kind)
	}

	return kinds
}

func schemaKey(group, version, kind string) string {
	if group == "" {
		return "io.k8s.api.core." + version + "." + kind
	}

	return "io.k8s.api." + group + "." + version + "." + kind
}
