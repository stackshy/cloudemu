package azure

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	azureprovider "github.com/stackshy/cloudemu/v2/providers/azure"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
)

// propertyOverlay remembers the request properties an ARM handler did not model
// (and therefore dropped), keyed by the resource's ARM id. It lets the Azure
// server echo unmodeled properties back on the create response and on later
// reads, instead of silently discarding them. Real Azure preserves properties
// it accepts, and a caller that sets one expects to read it back.
//
// The entries live in a PropertyStore. A served emulator passes the provider's
// snapshottable store, so they survive a persisted restart; a reset builds a
// fresh provider and so starts with an empty overlay.
type propertyOverlay struct {
	store PropertyStore
}

// PropertyStore holds the overlay entries by resource id.
// providers/azure/armoverlay.Mock implements it.
type PropertyStore interface {
	Capture(id string, props map[string]any)
	Lookup(id string) map[string]any
}

// newPropertyOverlay returns an overlay over store; a nil store gets a private
// in-memory one.
func newPropertyOverlay(store PropertyStore) *propertyOverlay {
	if store == nil {
		store = azureprovider.NewPropertyOverlay()
	}

	return &propertyOverlay{store: store}
}

// capture records the unmodeled properties for id, replacing any previous
// entry. An empty set clears the entry so a resource that no longer carries
// unmodeled properties (e.g. re-created without them) does not keep stale ones.
func (o *propertyOverlay) capture(id string, unmodeled map[string]any) {
	o.store.Capture(normalizeOverlayKey(id), unmodeled)
}

// lookup returns the unmodeled properties recorded for id, or nil.
func (o *propertyOverlay) lookup(id string) map[string]any {
	return o.store.Lookup(normalizeOverlayKey(id))
}

// normalizeOverlayKey lowercases the resource-group segment of an ARM resource
// id so overlay entries key case-insensitively on the resource group, matching
// ARM's case-insensitive resource-group semantics. A resource created under
// resourceGroups/rg-1 and read back via resourceGroups/RG-1 must resolve the
// same overlay entry; without this, the differently-cased read would miss and
// silently drop unmodeled properties. Only the resource-group segment is
// touched; the rest of the id (including the resource name) is left byte-for-
// byte, so distinct resources never collide. Applied identically on capture
// and lookup, so the internal map key is consistent regardless of the
// casing a request used; the response body's id is never altered.
func normalizeOverlayKey(id string) string {
	const marker = "/resourceGroups/"

	i := strings.Index(id, marker)
	if i < 0 {
		return id
	}

	start := i + len(marker)

	end := strings.IndexByte(id[start:], '/')
	if end < 0 {
		return id[:start] + strings.ToLower(id[start:])
	}

	end += start

	return id[:start] + strings.ToLower(id[start:end]) + id[end:]
}

// overlayHandler wraps a handler so that unmodeled properties on ARM
// resource requests survive into the response. It only engages for ARM resource
// paths (which begin with /subscriptions/) so the storage/table/queue
// data-plane handlers (which return XML or binary) are never buffered or
// rewritten. Non-JSON responses, error responses, and responses without a
// top-level id/properties pair pass through untouched. The provider drops the
// entries of a deleted resource (containers.Registry.PurgeExtensions).
type overlayHandler struct {
	server.Handler
	overlay *propertyOverlay
}

func (h *overlayHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasPrefix(r.URL.Path, "/subscriptions/") || isTagsAtScope(r.URL.Path) || isDeployment(r.URL.Path) ||
		isGenericResourceListing(r.URL.Path) {
		h.Handler.ServeHTTP(w, r)
		return
	}

	// API Management models its whole resource shape, so its responses are
	// never rewritten.
	echo := !isAPIManagement(r.URL.Path)

	var reqProps map[string]any
	if echo {
		reqProps = readRequestProperties(r)
	}

	rec := &captureWriter{ResponseWriter: w}
	h.Handler.ServeHTTP(rec, r)

	if !echo || !rec.rewrite(w, r, reqProps, h.overlay) {
		rec.flush(w)
	}
}

// isTagsAtScope reports whether path targets the Tags resource provider
// (Microsoft.Resources/tags/default). That handler fully models properties.tags,
// and Replace/Delete legitimately drop tag keys. The overlay, which only ever
// ADDS keys the response is missing, would wrongly resurrect a just-removed tag
// as an "unmodeled" property, so the path must bypass the overlay entirely.
func isTagsAtScope(path string) bool {
	const suffix = "/providers/Microsoft.Resources/tags/default"

	trimmed := strings.TrimRight(path, "/")

	return len(trimmed) > len(suffix) &&
		strings.EqualFold(trimmed[len(trimmed)-len(suffix):], suffix)
}

// isDeployment reports whether path targets Microsoft.Resources/deployments.
// The deployments handler models its whole resource shape, and a deployment's
// request properties (template, parameters, mode) are inputs rather than
// stored properties, so the overlay would wrongly echo them back on reads.
func isDeployment(path string) bool {
	lower := strings.ToLower(path)

	const segment = "/providers/microsoft.resources/deployments"

	i := strings.Index(lower, segment)
	if i < 0 {
		return false
	}

	rest := lower[i+len(segment):]

	return rest == "" || rest[0] == '/'
}

// isAPIManagement reports whether path targets Microsoft.ApiManagement. That
// handler models its whole resource shape, including the secrets it
// deliberately leaves out of responses (a secret named value, a subscription's
// keys, a logger's credentials); echoing the request properties back would
// leak them into every response and read.
func isAPIManagement(path string) bool {
	return strings.Contains(strings.ToLower(path), "/providers/microsoft.apimanagement/")
}

// readRequestProperties returns the request body's top-level "properties"
// object as a generic map, or nil when there is no JSON properties object. The
// body is restored so the downstream handler can read it again.
func readRequestProperties(r *http.Request) map[string]any {
	if r.Body == nil {
		return nil
	}

	body, err := readAndRestoreBody(r)
	if err != nil || len(body) == 0 {
		return nil
	}

	var envelope struct {
		Properties map[string]any `json:"properties"`
	}

	if json.Unmarshal(body, &envelope) != nil {
		return nil
	}

	return envelope.Properties
}

// readAndRestoreBody reads the whole request body and resets r.Body so the
// downstream handler still sees it.
func readAndRestoreBody(r *http.Request) ([]byte, error) {
	var buf bytes.Buffer

	if _, err := buf.ReadFrom(r.Body); err != nil {
		return nil, err
	}

	_ = r.Body.Close()
	body := buf.Bytes()
	r.Body = io.NopCloser(bytes.NewReader(body))

	return body, nil
}

// captureWriter buffers a handler's response so the middleware can inspect and,
// when appropriate, rewrite the JSON body before it reaches the client.
type captureWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (c *captureWriter) WriteHeader(status int) { c.status = status }

// Unwrap lets wire.NoteError reach the writer below.
func (c *captureWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

func (c *captureWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}

	return c.body.Write(p)
}

// flush writes the captured response through unchanged.
func (c *captureWriter) flush(w http.ResponseWriter) {
	if c.status == 0 {
		c.status = http.StatusOK
	}

	// Every wrapped ARM response is JSON; pin the content type at the sink so a
	// reflected request value in the body can never be sniffed as HTML.
	writeJSONResponse(w, c.status, c.body.Bytes())
}

// writeJSONResponse writes an application/json response body, forbidding MIME
// sniffing. Pinning the content type and nosniff at the sink is what keeps a
// reflected request value (echoed back into the body) from being interpreted as
// HTML by a browser.
func writeJSONResponse(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", azurearm.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// rewrite merges the recorded and request-carried unmodeled properties into the
// response and writes the result. It returns false (and writes nothing) when
// the response is not a rewritable ARM resource object, leaving the caller to
// flush the original bytes. A collection response ({"value": [...]}) is
// dispatched to rewriteList instead of the single-resource path below.
func (c *captureWriter) rewrite(
	w http.ResponseWriter, r *http.Request, reqProps map[string]any, overlay *propertyOverlay,
) bool {
	if c.status < 200 || c.status >= 300 {
		return false
	}

	if !strings.HasPrefix(c.Header().Get("Content-Type"), azurearm.ContentType) {
		return false
	}

	var resource map[string]any
	if json.Unmarshal(c.body.Bytes(), &resource) != nil {
		return false
	}

	if values, ok := resource["value"].([]any); ok {
		return c.rewriteList(w, resource, values, overlay)
	}

	id, ok := resource["id"].(string)
	if !ok || id == "" {
		return false
	}

	respProps, _ := resource["properties"].(map[string]any)

	unmodeled := captureUnmodeled(r, c.status, id, reqProps, respProps, overlay)

	if len(unmodeled) == 0 {
		return false
	}

	resource["properties"] = mergeProperties(respProps, unmodeled)

	rewritten, err := json.Marshal(resource)
	if err != nil {
		return false
	}

	writeJSONResponse(w, c.status, rewritten)

	return true
}

// rewriteList merges each list item's previously-recorded overlay entry into
// its own properties, keyed by the item's own "id". A collection list (e.g.
// RecordSets.ListByDnsZone) carries no request body to capture fresh
// unmodeled properties from; list is read-only, so this only replays what
// an earlier create/update on that same item already recorded; without it, a
// record set with unmodeled data (e.g. an MX or SRV DNS record set, whose
// MXRecords/SRVRecords are not natively modeled) loses that data specifically
// on the list response while a single GET on it still returns it correctly.
func (c *captureWriter) rewriteList(
	w http.ResponseWriter, resource map[string]any, values []any, overlay *propertyOverlay,
) bool {
	changed := false

	for _, v := range values {
		item, ok := v.(map[string]any)
		if !ok {
			continue
		}

		id, ok := item["id"].(string)
		if !ok || id == "" {
			continue
		}

		unmodeled := overlay.lookup(id)
		if len(unmodeled) == 0 {
			continue
		}

		respProps, _ := item["properties"].(map[string]any)
		item["properties"] = mergeProperties(respProps, unmodeled)
		changed = true
	}

	if !changed {
		return false
	}

	rewritten, err := json.Marshal(resource)
	if err != nil {
		return false
	}

	writeJSONResponse(w, c.status, rewritten)

	return true
}

// captureUnmodeled resolves the unmodeled properties to merge into this
// response and updates the overlay store. The overlay is only rewritten when
// the request actually carried a properties object. A lifecycle action
// (POST start/stop/restart) or any request without properties leaves the
// stored set intact, so it is never wiped by a subsequent bodiless call. A PUT
// replaces the set (full-replace semantics); a PATCH unions the freshly
// unmodeled keys over the stored ones, so a partial update keeps earlier
// preserved keys it did not resend.
func captureUnmodeled(
	r *http.Request, status int, id string, reqProps, respProps map[string]any, overlay *propertyOverlay,
) map[string]any {
	// A new resource has nothing of an earlier one with its id. The provider
	// does not know a private overlay, so it cannot clear that on a delete.
	if r.Method == http.MethodPut && status == http.StatusCreated {
		overlay.capture(id, nil)
	}

	stored := overlay.lookup(id)
	if len(reqProps) == 0 {
		return stored
	}

	fresh := missingProperties(reqProps, respProps, echoScope{resourceID: id})
	if r.Method == http.MethodPatch {
		fresh = mergeProperties(fresh, stored)
	}

	overlay.capture(id, fresh)

	return fresh
}

// echoScope says where in a resource's properties a key sits, for the
// path-aware rules of writeOnlyProperty. parent is the key whose object holds
// it (empty at the properties root) and grandparent the key above that. An
// array element has the scope of its array.
type echoScope struct {
	resourceID  string
	parent      string
	grandparent string
}

// child returns the scope of the keys inside the object or array stored under
// key.
func (s echoScope) child(key string) echoScope {
	return echoScope{resourceID: s.resourceID, parent: key, grandparent: s.parent}
}

// writeOnlyProperty reports whether an ARM request-body property key is a
// write-only secret that real Azure accepts on write but never returns on a
// read. Such a key must never be captured by the overlay or echoed back:
// because the owning handler deliberately omits it from its response (mirroring
// Azure), the generic overlay would otherwise treat it as an unmodeled property
// and reflect the caller's secret on the create response and on every later GET:
// a credential leak. Matched case-insensitively at any nesting depth, since
// missingProperties descends into nested objects.
//
// A key is treated as write-only in two ways:
//
// 1. Suffix rule (the robust guard against wholly-unmodeled subtrees captured
// verbatim): any key whose lowercased name ENDS WITH "password" or "secret".
// This covers every write-only credential input real Azure accepts but never
// echoes, regardless of the prefix a handler's model happens not to know:
//   - administratorLoginPassword: Microsoft.Sql/servers (server/azure/sql),
//     DBforMySQL/DBforPostgreSQL flexibleServers (mysqlflex/postgresflex) and
//     Cosmos DB for PostgreSQL clusters (cosmospostgresql); each toARM* omits it.
//   - adminPassword: VM osProfile (virtualmachines); the osProfile model has no
//     password field, so it is dropped.
//   - initialCassandraAdminPassword: managed Cassandra (managedcassandra);
//     toARMCluster omits it.
//   - password: Cosmos-PG role (toARMRole drops it) and Container Instances
//     imageRegistryCredentials[].password (the array is unmodeled, captured
//     verbatim, hence the []any recursion in sanitizeUnmodeled).
//   - secret: AKS servicePrincipalProfile.secret (armManagedClusterProperties
//     omits the whole block).
//   - serverAppSecret / clientSecret: AKS aadProfile.serverAppSecret and any
//     clientSecret-style field in a verbatim-captured subtree (aadProfile is
//     unmodeled). The sibling serverAppID (public) does not end in the suffix,
//     so it still round-trips, matching real Azure's aadProfile read.
//
// The suffix is a true endsWith, so it never touches a field that merely
// contains the word: secretName, secretUri, secretRef, clientSecretSetting,
// passwordPolicy and the plural list outputs secrets/accessKeys are all
// preserved. Verified by sweeping every server/azure response/toARM* struct: no
// field a handler RETURNS has a json name ending in "password" or "secret". The
// sole password-ending returned field is the Container Instances exec action's
// `password`, a bare {webSocketUri, password} object with no id/properties. The
// overlay only rewrites ARM resources and only ever ADDS unmodeled keys onto a
// properties map (it never removes a handler's own fields), so that response is
// untouched. Output credential keys a client never sends on write
// (primaryKey/secondaryKey/accessKeys/connectionString) never enter the
// request-capture path and are correctly left alone.
//
// 2. Exact-match keys: the Notification Hubs PNS credential blocks, which
// carry secrets but do not end in the suffixes, and the API Management
// delegation validationKey (served only by its listSecrets action). toHubJSON
// (notificationhubs) models only name/registrationTtl and drops these; real Azure serves them only
// via GetPnsCredentials, never the generic hub GET. Each is an object, so
// denylisting the key skips the whole credential subtree.
//
// 3. Path-aware rules: azureFile.accountKey (Container Apps environment
// storages) is write-only only under an azureFile parent, so an accountKey on
// any other resource round-trips. storageAccessKey (SQL virtual machines) is
// write-only only under autoBackupSettings. A bare "value" key is write-only only when its immediate
// containing key is "secrets": Container Apps configuration.secrets[].value,
// the one secret input whose owning handler models the secret (echoing its name)
// but omits the value on read, exactly as real Azure does (values are served
// only via listSecrets). toConfigResponse therefore returns {name} per secret,
// so the overlay would otherwise see "value" as missing from the response and
// re-inject the caller's cleartext secret on every later GET. Scoping the skip
// to the "secrets" parent is deliberate: a global bare-"value" denylist would
// over-match every unmodeled "value" elsewhere (env vars, DNS records, tags),
// silently dropping legitimate round-tripped data.
//
// 4. Machine Learning datastore and connection credentials: a key under
// credentials, or under credentials.secrets, is write-only on those two
// resources. Azure returns the key only from listSecrets. A preview datastore
// keytab under credentials.secrets is the same kind of secret. A plain "key"
// elsewhere, including under another "secrets" object or on another resource,
// stays ordinary data.
//
// The rule is matched case-insensitively at any nesting depth (missingProperties
// and sanitizeUnmodeled recurse into nested objects and arrays, threading the
// containing keys in scope), and never suppresses a field a handler legitimately
// returns.
func writeOnlyProperty(scope echoScope, key string) bool {
	lower := strings.ToLower(key)

	if machineLearningCredentialSecret(scope, lower) {
		return true
	}

	if strings.HasSuffix(lower, "password") || strings.HasSuffix(lower, "secret") {
		return true
	}

	switch lower {
	case "value":
		return strings.EqualFold(scope.parent, "secrets")
	case "accountkey":
		// Write-only only inside the Container Apps environment storage's
		// azureFile block; a modeled or unmodeled accountKey anywhere else (a
		// Cosmos or Storage resource echoing a name, say) is ordinary data.
		return strings.EqualFold(scope.parent, "azureFile")
	case "storageaccesskey":
		// The storage key of a SQL virtual machine's automated backup.
		return strings.EqualFold(scope.parent, "autoBackupSettings")
	case "gcmcredential", "apnscredential", "wnscredential",
		"admcredential", "baiducredential", "mpnscredential",
		"browsercredential", "xiaomicredential",
		// API Management delegation settings: the validation key is accepted on
		// PUT and served only by portalsettings/delegation/listSecrets.
		"validationkey",
		// VM extensions: protectedSettings is accepted on PUT and never returned.
		"protectedsettings":
		return true
	default:
		return false
	}
}

// secretKeyName is the name of the key member in the credentials of a datastore
// or a workspace connection.
const secretKeyName = "key"

// machineLearningCredentialSecret reports whether key, already lowercased, is a
// write-only secret on a Machine Learning datastore or workspace connection.
// Azure accepts these on write and returns them only from listSecrets. The
// match is limited to those two resources so a plain key elsewhere stays data.
// Password-style names (clientSecret, password) are already covered by the
// suffix rule in writeOnlyProperty.
func machineLearningCredentialSecret(scope echoScope, lower string) bool {
	if !isMachineLearningCredentialResource(scope.resourceID) &&
		!isCognitiveServicesConnectionResource(scope.resourceID) {
		return false
	}

	switch {
	case strings.EqualFold(scope.parent, "credentials"):
		switch lower {
		case secretKeyName, "keys", "sas", "pat", "developertoken", "refreshtoken", "securitytoken", "secretaccesskey":
			return true
		}
	case strings.EqualFold(scope.parent, "secrets") && strings.EqualFold(scope.grandparent, "credentials"):
		switch lower {
		case secretKeyName, "sastoken", "certificate", "kerberoskeytab":
			return true
		}
	}

	return false
}

// isMachineLearningCredentialResource reports whether resourceID names a
// Machine Learning datastore or workspace connection:
// .../workspaces/{workspace}/{datastores|connections}/{name}. The segments are
// matched by position, because a workspace can itself be named "connections".
func isMachineLearningCredentialResource(resourceID string) bool {
	const provider = "/providers/microsoft.machinelearningservices/"

	_, path, found := strings.Cut(strings.ToLower(resourceID), provider)
	if !found {
		return false
	}

	// workspaces, workspace name, resource type, resource name.
	const segmentCount = 4

	segments := strings.Split(path, "/")
	if len(segments) != segmentCount || segments[0] != "workspaces" {
		return false
	}

	return segments[2] == "datastores" || segments[2] == "connections"
}

// isCognitiveServicesConnectionResource reports whether resourceID names a
// Cognitive Services account or project connection:
// .../accounts/{account}/connections/{name} or
// .../accounts/{account}/projects/{project}/connections/{name}.
func isCognitiveServicesConnectionResource(resourceID string) bool {
	const (
		provider            = "/providers/microsoft.cognitiveservices/"
		accountsSegment     = "accounts"
		connectionsSegment  = "connections"
		accountConnSegments = 4
		projectConnSegments = 6
	)

	_, path, found := strings.Cut(strings.ToLower(resourceID), provider)
	if !found {
		return false
	}

	segments := strings.Split(path, "/")
	if len(segments) == accountConnSegments {
		return segments[0] == accountsSegment && segments[2] == connectionsSegment
	}

	if len(segments) == projectConnSegments {
		return segments[0] == accountsSegment && segments[2] == "projects" && segments[4] == connectionsSegment
	}

	return false
}

// sanitizeUnmodeled deep-copies a captured request value with every write-only
// secret key (writeOnlyProperty) removed at every depth. It guards the wholesale
// capture path in missingProperties: when the handler drops an entire object or
// array, it is preserved as-is, so a secret nested inside it would otherwise
// slip past the per-key denylist. Both objects (map[string]any) and arrays
// ([]any, e.g. imageRegistryCredentials[].password) are recursed and deep-copied
// so no request-owned map or slice is aliased into the overlay store; any other
// value passes through unchanged. scope is the scope of the keys inside v, so the
// path-aware write-only rules (a "value" under "secrets") apply inside
// verbatim-captured subtrees too; array elements inherit their array's scope.
func sanitizeUnmodeled(v any, scope echoScope) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))

		for k, val := range t {
			if writeOnlyProperty(scope, k) {
				continue
			}

			out[k] = sanitizeUnmodeled(val, scope.child(k))
		}

		return out
	case []any:
		out := make([]any, len(t))
		for i, el := range t {
			out[i] = sanitizeUnmodeled(el, scope)
		}

		return out
	default:
		return v
	}
}

// isZeroScalarJSON reports whether v is the JSON zero value for a scalar type:
// null, "", false, or 0. Only scalars are classified; maps and slices always
// return false here (missingEntry drops an empty object separately, and an
// empty array is still captured verbatim).
func isZeroScalarJSON(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return t == ""
	case bool:
		return !t
	case float64:
		return t == 0
	default:
		return false
	}
}

// missingProperties returns the entries of req that resp does not already carry,
// descending into nested objects, and, element-by-element, into arrays of
// objects, so an unmodeled leaf under a modeled parent (or under a modeled
// array element, e.g. a vnet inline subnet or a VM data disk) is still captured.
// A key present in both as scalars is considered modeled (the handler owns it)
// and is omitted. Write-only secret keys (writeOnlyProperty) are skipped at
// every level so they are never captured, persisted, or echoed. scope is the
// scope of req's keys, threaded so the path-aware write-only rules can see a
// key's containers.
func missingProperties(req, resp map[string]any, scope echoScope) map[string]any {
	if len(req) == 0 {
		return nil
	}

	out := map[string]any{}

	for k, reqVal := range req {
		if writeOnlyProperty(scope, k) {
			continue
		}

		respVal, present := resp[k]
		if val, keep := missingEntry(k, reqVal, respVal, present, scope); keep {
			out[k] = val
		}
	}

	if len(out) == 0 {
		return nil
	}

	return out
}

// missingEntry decides what a single request key k contributes to its object's
// diff: it returns the value to store under k and whether to store it. Split out
// of missingProperties so each shape (absent, nested object, nested array) reads
// as one branch. scope is the scope of k itself.
func missingEntry(k string, reqVal, respVal any, present bool, scope echoScope) (any, bool) {
	if !present {
		// A request scalar at its JSON zero value (null/""/false/0) that the
		// response doesn't echo is far more likely a field the handler DOES
		// model, and correctly dropped via omitempty because a PATCH just set it
		// back to its default, than genuinely unmodeled data worth preserving.
		// Azure SQL's PATCH-to-clear elasticPoolId (set it to "" to remove a
		// database from its elastic pool) is exactly this shape: without this
		// guard, the overlay "helpfully" re-injected the just-cleared "" back into
		// every future response, resurrecting pool membership the request
		// explicitly removed. A non-zero scalar or a populated object/array is
		// still captured verbatim below; this only narrows the false-positive
		// case of a zero scalar.
		if isZeroScalarJSON(reqVal) {
			return nil, false
		}

		// An empty request object carries no data, and real ARM omits it from
		// the read rather than echoing {}. azurerm sends
		// "additionalCapabilities": {} on every VM PUT whose config has no
		// additional_capabilities block; echoing it back made the provider
		// flatten a block of false values and plan a permanent diff.
		if obj, ok := reqVal.(map[string]any); ok && len(obj) == 0 {
			return nil, false
		}

		// A wholly-unmodeled object is captured verbatim, so strip any write-only
		// secret nested inside it: the per-key skip in the caller only covers
		// keys the loop visits directly, not those buried in a subtree the handler
		// dropped entirely (e.g. a VM osProfile the response omits, carrying
		// adminPassword).
		return sanitizeUnmodeled(reqVal, scope.child(k)), true
	}

	if reqChild, ok := reqVal.(map[string]any); ok {
		respChild, ok := respVal.(map[string]any)
		if !ok {
			return nil, false
		}

		nested := missingProperties(reqChild, respChild, scope.child(k))

		return nested, len(nested) > 0
	}

	if reqArr, ok := reqVal.([]any); ok {
		respArr, ok := respVal.([]any)
		if !ok {
			return nil, false
		}

		nested := missingArrayElements(reqArr, respArr, scope.child(k))

		return nested, nested != nil
	}

	return nil, false
}

// missingArrayElements diffs a request array against the response array that a
// handler returned for the same key, element by element and aligned by index,
// so unmodeled sub-fields on an array element (e.g. an inline subnet's or a data
// disk's un-modeled property) survive round-trip the same way nested-object
// sub-fields already do. It returns an []any positionally aligned to the request
// prefix, each entry being that element's own missingProperties diff (or nil
// when the element carries nothing unmodeled), or nil overall when no element
// has anything to carry.
//
// It never describes more elements than BOTH sides have (n = min): the handler
// alone decides how many elements the response holds, so a request longer than
// the response contributes nothing for the surplus (no phantom elements), and a
// request shorter than the response simply leaves the response tail unenriched.
// Only object elements paired with object elements are diffed; a scalar element
// present in both is left to the handler (a wholly-unmodeled scalar array is
// captured verbatim by the caller's !present branch instead). scope is the
// scope inside this array, passed to each element's diff so a path-aware
// write-only rule (a "value" under "secrets") sees the array's key.
func missingArrayElements(req, resp []any, scope echoScope) []any {
	n := len(resp)
	if len(req) < n {
		n = len(req)
	}

	out := make([]any, n)

	found := false

	for i := 0; i < n; i++ {
		reqEl, reqOK := req[i].(map[string]any)
		respEl, respOK := resp[i].(map[string]any)

		if reqOK && respOK {
			if nested := missingProperties(reqEl, respEl, scope); len(nested) > 0 {
				out[i] = nested
				found = true
			}
		}
	}

	if !found {
		return nil
	}

	return out
}

// mergeProperties overlays the unmodeled properties onto resp without
// overwriting any key resp already carries (the handler/driver is authoritative
// for the properties it models). Nested objects, and, element by element,
// arrays of objects, are merged recursively.
func mergeProperties(resp, unmodeled map[string]any) map[string]any {
	// Size the map to resp and let it grow for the unmodeled keys: summing the
	// two lengths as a capacity hint is a pointless overflow risk for no gain.
	out := make(map[string]any, len(resp))
	for k, v := range resp {
		out[k] = v
	}

	for k, addVal := range unmodeled {
		existing, present := out[k]
		if !present {
			out[k] = addVal
			continue
		}

		if existingChild, ok := existing.(map[string]any); ok {
			if addChild, ok := addVal.(map[string]any); ok {
				out[k] = mergeProperties(existingChild, addChild)
			}

			continue
		}

		if existingArr, ok := existing.([]any); ok {
			if addArr, ok := addVal.([]any); ok {
				out[k] = mergeArrayElements(existingArr, addArr)
			}
		}
	}

	return out
}

// mergeArrayElements enriches each response array element with the unmodeled
// sub-fields captured for it, aligned by index: the apply-side mirror of
// missingArrayElements. It preserves the response array exactly: same length,
// same order, same elements, only adding back per-element unmodeled sub-fields
// (via mergeProperties, which never overwrites a modeled field). It never
// appends elements the response does not have (the handler owns element count)
// and never indexes past either slice; elements the overlay has nothing for, and
// any element that is not an object on both sides, pass through unchanged.
func mergeArrayElements(resp, unmodeled []any) []any {
	out := make([]any, len(resp))
	copy(out, resp)

	n := len(unmodeled)
	if len(resp) < n {
		n = len(resp)
	}

	for i := 0; i < n; i++ {
		add, addOK := unmodeled[i].(map[string]any)
		if !addOK || len(add) == 0 {
			continue
		}

		base, baseOK := out[i].(map[string]any)
		if !baseOK {
			continue
		}

		out[i] = mergeProperties(base, add)
	}

	return out
}
