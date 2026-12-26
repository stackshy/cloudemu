package cloudfunctions

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	cfprov "github.com/stackshy/cloudemu/v2/providers/gcp/cloudfunctions"
	"github.com/stackshy/cloudemu/v2/server/gcp/lro"
)

// gen2Function is the GCP Cloud Functions gen2 (v2 API) resource shape. gen2 is
// the modern default (functions/apiv2, terraform google_cloudfunctions2_function)
// and is an entirely different resource from v1: the code and its build are
// described by buildConfig, the deployed Cloud Run service by serviceConfig, and
// event-driven functions by eventTrigger. CloudEmu does not build or run gen2
// code, so it round-trips the request and synthesizes the output-only fields real
// GCP fills in (state ACTIVE, environment GEN_2, serviceConfig.uri, build, etc.).
type gen2Function struct {
	Name          string             `json:"name,omitempty"`
	Environment   string             `json:"environment,omitempty"`
	Description   string             `json:"description,omitempty"`
	State         string             `json:"state,omitempty"`
	URL           string             `json:"url,omitempty"`
	UpdateTime    string             `json:"updateTime,omitempty"`
	CreateTime    string             `json:"createTime,omitempty"`
	Labels        map[string]string  `json:"labels,omitempty"`
	BuildConfig   *gen2BuildConfig   `json:"buildConfig,omitempty"`
	ServiceConfig *gen2ServiceConfig `json:"serviceConfig,omitempty"`
	EventTrigger  *gen2EventTrigger  `json:"eventTrigger,omitempty"`
	KMSKeyName    string             `json:"kmsKeyName,omitempty"`

	// revisionSeq tracks the deployed-revision generation so a patch cuts a fresh
	// serviceConfig.revision, matching a real gen2 redeploy. Not serialized.
	revisionSeq int `json:"-"`
}

type gen2BuildConfig struct {
	Build                string            `json:"build,omitempty"`
	Runtime              string            `json:"runtime,omitempty"`
	EntryPoint           string            `json:"entryPoint,omitempty"`
	Source               *gen2Source       `json:"source,omitempty"`
	DockerRegistry       string            `json:"dockerRegistry,omitempty"`
	DockerRepository     string            `json:"dockerRepository,omitempty"`
	EnvironmentVariables map[string]string `json:"environmentVariables,omitempty"`
	ServiceAccount       string            `json:"serviceAccount,omitempty"`
	WorkerPool           string            `json:"workerPool,omitempty"`
	SourceToken          string            `json:"sourceToken,omitempty"`
	// At most one of the update policies is set. onDeployUpdatePolicy holds only
	// an output-only runtimeVersion, which the emulator does not resolve.
	AutomaticUpdatePolicy *struct{} `json:"automaticUpdatePolicy,omitempty"`
	OnDeployUpdatePolicy  *struct{} `json:"onDeployUpdatePolicy,omitempty"`
}

// gen2Source is the buildConfig.source union: one of the fields is set. gitUri
// is only valid for a 1st gen function.
type gen2Source struct {
	StorageSource *gen2StorageSource `json:"storageSource,omitempty"`
	RepoSource    *gen2RepoSource    `json:"repoSource,omitempty"`
	GitURI        string             `json:"gitUri,omitempty"`
}

// gen2RepoSource is a source in Cloud Source Repositories.
type gen2RepoSource struct {
	ProjectID  string `json:"projectId,omitempty"`
	RepoName   string `json:"repoName,omitempty"`
	BranchName string `json:"branchName,omitempty"`
	TagName    string `json:"tagName,omitempty"`
	CommitSHA  string `json:"commitSha,omitempty"`
	Dir        string `json:"dir,omitempty"`
}

type gen2StorageSource struct {
	Bucket     string     `json:"bucket,omitempty"`
	Object     string     `json:"object,omitempty"`
	Generation int64Field `json:"generation,omitempty"`
	// SourceUploadURL is the upload URL a 1st gen function was deployed from.
	SourceUploadURL string `json:"sourceUploadUrl,omitempty"`
}

type gen2ServiceConfig struct {
	Service              string            `json:"service,omitempty"`
	URI                  string            `json:"uri,omitempty"`
	ServiceAccountEmail  string            `json:"serviceAccountEmail,omitempty"`
	AvailableMemory      string            `json:"availableMemory,omitempty"`
	AvailableCPU         string            `json:"availableCpu,omitempty"`
	TimeoutSeconds       int32Field        `json:"timeoutSeconds,omitempty"`
	IngressSettings      string            `json:"ingressSettings,omitempty"`
	EnvironmentVariables map[string]string `json:"environmentVariables,omitempty"`
	Revision             string            `json:"revision,omitempty"`
	MaxInstanceCount     int32Field        `json:"maxInstanceCount,omitempty"`
	MinInstanceCount     int32Field        `json:"minInstanceCount,omitempty"`
	// MaxInstanceRequestConcurrency is the per-instance concurrent-request cap real
	// gen2 defaults to 1; a client (terraform max_instance_request_concurrency) that
	// sets it must read it back, and it must be present on GET so an unset value is
	// the real default rather than a missing field.
	MaxInstanceRequestConcurrency int32Field `json:"maxInstanceRequestConcurrency,omitempty"`
	// AllTrafficOnLatestRevision reports whether 100% of traffic routes to the newest
	// revision. Real gen2 defaults it to true, and terraform's
	// service_config.all_traffic_on_latest_revision defaults to true too. Omitting
	// it from the response makes terraform read false and diff true->false on every
	// plan (perpetual drift). But false is a legitimate explicit value (GCF then honors
	// the underlying Cloud Run service's existing traffic split), so it is modeled as a
	// pointer: nil (unset) defaults to true, while an explicit true or false round-trips
	// unchanged. It is not omitempty. After defaulting, the pointer is always non-nil,
	// so the field always serializes as a real bool (never null).
	AllTrafficOnLatestRevision *bool `json:"allTrafficOnLatestRevision"`

	SecretEnvironmentVariables []gen2SecretEnv    `json:"secretEnvironmentVariables,omitempty"`
	SecretVolumes              []gen2SecretVolume `json:"secretVolumes,omitempty"`
	VPCConnector               string             `json:"vpcConnector,omitempty"`
	VPCConnectorEgressSettings string             `json:"vpcConnectorEgressSettings,omitempty"`

	BinaryAuthorizationPolicy string                 `json:"binaryAuthorizationPolicy,omitempty"`
	SecurityLevel             string                 `json:"securityLevel,omitempty"`
	DirectVPCEgress           string                 `json:"directVpcEgress,omitempty"`
	DirectVPCNetworkInterface []gen2NetworkInterface `json:"directVpcNetworkInterface,omitempty"`
}

// gen2NetworkInterface is one serviceConfig.directVpcNetworkInterface entry.
type gen2NetworkInterface struct {
	Network    string   `json:"network,omitempty"`
	Subnetwork string   `json:"subnetwork,omitempty"`
	Tags       []string `json:"tags,omitempty"`
}

// gen2SecretEnv is one serviceConfig.secretEnvironmentVariables entry.
type gen2SecretEnv struct {
	Key       string `json:"key,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Version   string `json:"version,omitempty"`
}

// gen2SecretVolume is one serviceConfig.secretVolumes entry.
type gen2SecretVolume struct {
	MountPath string `json:"mountPath,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Secret    string `json:"secret,omitempty"`
	Versions  []struct {
		Version string `json:"version,omitempty"`
		Path    string `json:"path,omitempty"`
	} `json:"versions,omitempty"`
}

type gen2EventTrigger struct {
	Trigger             string            `json:"trigger,omitempty"`
	TriggerRegion       string            `json:"triggerRegion,omitempty"`
	EventType           string            `json:"eventType,omitempty"`
	EventFilters        []gen2EventFilter `json:"eventFilters,omitempty"`
	PubsubTopic         string            `json:"pubsubTopic,omitempty"`
	ServiceAccountEmail string            `json:"serviceAccountEmail,omitempty"`
	RetryPolicy         string            `json:"retryPolicy,omitempty"`
	// Service is the hostname of the event source of a 1st gen function.
	Service string `json:"service,omitempty"`
	// Channel is the Eventarc channel that carries partner events.
	Channel string `json:"channel,omitempty"`
}

// gen2EventFilter is one eventTrigger.eventFilters entry: a non-Pub/Sub gen2
// trigger (e.g. Cloud Storage) binds to a specific source resource by
// filtering on a CloudEvent attribute (a storage trigger filters on
// attribute "bucket") rather than the pubsubTopic field Pub/Sub triggers use.
type gen2EventFilter struct {
	Attribute string `json:"attribute,omitempty"`
	Operator  string `json:"operator,omitempty"`
	Value     string `json:"value,omitempty"`
}

// listGen2Response is the {functions, nextPageToken} envelope of v2 list.
type listGen2Response struct {
	Functions     []gen2Function `json:"functions"`
	NextPageToken string         `json:"nextPageToken,omitempty"`
}

// gen2UploadURLResponse is the body of v2 functions:generateUploadUrl.
type gen2UploadURLResponse struct {
	UploadURL     string             `json:"uploadUrl"`
	StorageSource *gen2StorageSource `json:"storageSource,omitempty"`
}

// gen2DownloadURLResponse is the body of v2 functions:generateDownloadUrl.
type gen2DownloadURLResponse struct {
	DownloadURL string `json:"downloadUrl"`
}

// v2Path holds the parsed components of a /v2/projects/... Cloud Functions URL.
// For an operation poll, name carries the operation id.
type v2Path struct {
	project     string
	location    string
	name        string
	action      string
	isOperation bool
	isRuntimes  bool
}

func (p v2Path) fullName() string {
	return "projects/" + p.project + "/locations/" + p.location + "/functions/" + p.name
}

// matchesV2 reports whether path is a v2 Cloud Functions URL this handler owns.
// It claims the functions collection/resource unconditionally, but only claims
// an operation poll whose id carries the gen2OpPrefix. Cloud Run also matches
// /v2/projects/{p}/locations/{l}/operations/... and is registered after this
// handler, so the prefix keeps the two disjoint.
func matchesV2(path string) bool {
	p, ok := parseV2Path(path)
	if !ok {
		return false
	}

	if p.isOperation {
		return strings.HasPrefix(p.name, gen2OpPrefix)
	}

	return true
}

// parseV2Path extracts the components of a v2 URL:
//
//	/v2/projects/{p}/locations/{l}/functions
//	/v2/projects/{p}/locations/{l}/functions/{name}
//	/v2/projects/{p}/locations/{l}/functions/{name}:{action}
//	/v2/projects/{p}/locations/{l}/functions:{action}
//	/v2/projects/{p}/locations/{l}/operations/{op}
func parseV2Path(path string) (v2Path, bool) {
	rest := strings.TrimPrefix(path, v2PathPrefix)
	parts := strings.Split(rest, "/")

	const (
		minParts    = 4
		idxProject  = 0
		idxScope    = 1
		idxLocation = 2
		idxType     = 3
		idxName     = 4
	)

	if len(parts) < minParts || parts[idxScope] != locationsSeg {
		return v2Path{}, false
	}

	out := v2Path{project: parts[idxProject], location: parts[idxLocation]}

	switch parts[idxType] {
	case runtimesSeg:
		out.isRuntimes = true

		return out, len(parts) == idxName
	case operationsSeg:
		if len(parts) <= idxName {
			return v2Path{}, false
		}

		out.isOperation = true
		out.name = strings.Join(parts[idxName:], "/")

		return out, true
	case functionsSeg:
		if len(parts) > idxName {
			out.name, out.action = splitNameAction(strings.Join(parts[idxName:], "/"))
		}

		return out, true
	default:
		if base, action, ok := splitColon(parts[idxType]); ok && base == functionsSeg {
			out.action = action
			return out, true
		}

		return v2Path{}, false
	}
}

// splitNameAction splits "{name}:{action}"; the action is empty without one.
func splitNameAction(s string) (name, action string) {
	name, action, _ = splitColon(s)

	return name, action
}

// serveV2 routes a v2 Cloud Functions request by URL shape.
func (h *Handler) serveV2(w http.ResponseWriter, r *http.Request) {
	p, ok := parseV2Path(r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unsupported path")
		return
	}

	if p.isOperation {
		h.serveV2Operation(w, r, p)
		return
	}

	if p.isRuntimes {
		h.listRuntimes(w, r)
		return
	}

	if p.action != "" {
		h.serveV2Action(w, r, p)
		return
	}

	if p.name != "" {
		h.serveV2Resource(w, r, p)
		return
	}

	h.serveV2Collection(w, r, p)
}

func (h *Handler) serveV2Action(w http.ResponseWriter, r *http.Request, p v2Path) {
	switch p.action {
	case actionGenerateUploadURL:
		h.generateUploadURLV2(w, r, p)
	case actionGenerateDownloadURL:
		h.generateDownloadURLV2(w, r, p)
	case actionGetIamPolicy, actionSetIamPolicy:
		h.serveV2IamPolicy(w, r, p)
	case actionTestIamPermissions:
		h.serveV2TestIamPermissions(w, r, p)
	case actionCall:
		if p.name == "" {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown method: "+p.action)
			return
		}

		h.serveV2Call(w, r, p)
	default:
		writeError(w, http.StatusNotFound, "NOT_FOUND", "unknown method: "+p.action)
	}
}

func (h *Handler) serveV2Resource(w http.ResponseWriter, r *http.Request, p v2Path) {
	switch r.Method {
	case http.MethodGet:
		h.getV2(w, r, p)
	case http.MethodPatch:
		h.patchV2(w, r, p)
	case http.MethodDelete:
		h.deleteV2(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *Handler) serveV2Collection(w http.ResponseWriter, r *http.Request, p v2Path) {
	switch r.Method {
	case http.MethodPost:
		h.createV2(w, r, p)
	case http.MethodGet:
		h.listV2(w, r, p)
	default:
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	}
}

func (h *Handler) createV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	var body gen2Function
	if !decodeJSON(w, r, &body, gen2FunctionEnums) {
		return
	}

	name := lastSegment(body.Name)
	if name == "" {
		name = r.URL.Query().Get("functionId")
	}

	if name == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "functionId is required")
		return
	}

	p.name = name
	key := p.fullName()

	if err := h.validateGen2(&body); err != nil {
		writeErr(w, err)
		return
	}

	fn := body
	fn.revisionSeq = 1
	computeGen2Outputs(&fn, p, true)

	// Register the gen2 function in the shared serverless driver so :call and
	// event delivery resolve it like gen1. The driver is the authority on name
	// uniqueness across gen1 AND gen2, so a duplicate create is rejected here
	// before anything lands in the gen2 map.
	if err := h.registerGen2Driver(r.Context(), name, &fn); err != nil {
		writeErr(w, err)
		return
	}

	if err := h.deployRunService(r.Context(), p, &fn); err != nil {
		_ = h.fn.DeleteFunction(r.Context(), name)

		writeDeployErr(w, err)

		return
	}

	h.mu.Lock()
	if h.loadGen2(key) != nil {
		h.mu.Unlock()
		// The driver guards uniqueness, so this is unreachable in practice; roll
		// back the driver registration to keep the two stores consistent.
		_ = h.fn.DeleteFunction(r.Context(), name)
		writeError(w, http.StatusConflict, "ALREADY_EXISTS", "function "+name+" already exists")

		return
	}

	h.saveGen2(key, &fn)
	resp := h.loadGen2(key)
	h.mu.Unlock()

	h.finishV2LRO(w, p, resp, opCreate())
}

func (h *Handler) getV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	fn, err := h.functionForV2(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}

	// revision is only valid for a 1st gen function. Only its current version is
	// kept.
	rev := r.URL.Query().Get("revision")
	if rev != "" && fn.Environment == environmentGen1 && rev != fn.ServiceConfig.Revision {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "revision "+rev+" of function "+p.name+" not found")
		return
	}

	writeJSON(w, http.StatusOK, fn)
}

func (h *Handler) listV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	filter, ok := compileFilter(w, r)
	if !ok {
		return
	}

	fns, err := h.gen1ListForV2(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}

	h.mu.RLock()

	for _, name := range h.gen2Names() {
		if fn := h.loadGen2(name); fn != nil && inListScope(name, p) {
			fns = append(fns, *fn)
		}
	}
	h.mu.RUnlock()

	fns = slices.DeleteFunc(fns, func(fn gen2Function) bool { return !filter.Match(fn) })

	sort.Slice(fns, func(i, j int) bool { return fns[i].Name < fns[j].Name })

	page, next, err := paginate(len(fns), r.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, listGen2Response{
		Functions:     fns[page.start:page.end],
		NextPageToken: next,
	})
}

// inListScope reports whether the function named name belongs to the project
// and location a list asks for. Location "-" spans every location.
func inListScope(name string, p v2Path) bool {
	rest, ok := strings.CutPrefix(name, "projects/"+p.project+"/locations/")

	return ok && (p.location == "-" || strings.HasPrefix(rest, p.location+"/"))
}

func (h *Handler) patchV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	var body gen2Function
	if !decodeJSON(w, r, &body, gen2FunctionEnums) {
		return
	}

	updated, err := h.redeployGen2(r.Context(), p, &body, parseUpdateMask(r.URL.Query()))
	if err != nil {
		writeDeployErr(w, err)
		return
	}

	// Keep the driver-backed function in sync so a later :call / event delivery
	// runs the patched runtime, env and (if the patch carried new source) code.
	if err := h.syncGen2Driver(r.Context(), p.name, updated); err != nil {
		writeErr(w, err)
		return
	}

	h.finishV2LRO(w, p, updated, opUpdate())
}

// redeployGen2 merges a patch onto a copy of the function and stores it only
// once the rules and Cloud Run accept it, so a rejected patch changes nothing.
func (h *Handler) redeployGen2(
	ctx context.Context, p v2Path, body *gen2Function, mask updateMask,
) (*gen2Function, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	key := p.fullName()

	fn := h.loadGen2(key)
	if fn == nil {
		return nil, cerrors.Newf(cerrors.NotFound, "function %s not found", p.name)
	}

	fn.revisionSeq++

	mergeGen2(fn, body, mask)

	if err := h.validateGen2(fn); err != nil {
		return nil, err
	}

	computeGen2Outputs(fn, p, false)

	if err := h.deployRunService(ctx, p, fn); err != nil {
		return nil, err
	}

	h.saveGen2(key, fn)

	return fn, nil
}

// validateGen2 applies the v2 deploy rules to a function.
func (h *Handler) validateGen2(fn *gen2Function) error {
	var runtime string
	if fn.BuildConfig != nil {
		runtime = fn.BuildConfig.Runtime
	}

	if err := h.validateRuntimeForEnv("function.build_config.runtime", runtime, cfprov.EnvironmentGen2); err != nil {
		return err
	}

	if fn.EventTrigger != nil {
		filters := make([]cfprov.EventFilter, len(fn.EventTrigger.EventFilters))
		for i, f := range fn.EventTrigger.EventFilters {
			filters[i] = cfprov.EventFilter{Attribute: f.Attribute, Operator: f.Operator, Value: f.Value}
		}

		return cfprov.ValidateGen2EventTrigger(cfprov.Gen2EventTrigger{
			EventType:    fn.EventTrigger.EventType,
			PubsubTopic:  fn.EventTrigger.PubsubTopic,
			EventFilters: filters,
		})
	}

	return nil
}

func (h *Handler) deleteV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	key := p.fullName()

	h.mu.Lock()

	fn := h.loadGen2(key)
	h.docs.DeleteDocument(gen2DocPrefix + key)

	h.mu.Unlock()

	if fn == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "function "+p.name+" not found")
		return
	}

	h.iam.Delete(key)

	if err := h.deleteRunService(r.Context(), p); err != nil {
		writeErr(w, err)
		return
	}

	// Drop the driver-backed function too so the invoke path no longer resolves
	// it. Best-effort: a missing driver entry is not an error.
	_ = h.fn.DeleteFunction(r.Context(), p.name)

	op := h.mintV2Operation(p, emptyResponse(), operationMetadata(p, fn, opDelete()))
	writeJSON(w, http.StatusOK, op)
}

// finishV2LRO stores and returns the completed create/patch operation. Real gen2
// deploys are long-running; the emulator reconciles synchronously and returns
// done=true with the function so a client's first poll (or the inline response)
// already sees ACTIVE.
func (h *Handler) finishV2LRO(w http.ResponseWriter, p v2Path, fn *gen2Function, kind opKind) {
	op := h.mintV2Operation(p, resourceAsResponseV2(fn), operationMetadata(p, fn, kind))
	writeJSON(w, http.StatusOK, op)
}

// mintV2Operation builds a done=true operation with a gen2-prefixed name and
// records it so a later Operations.Get poll returns the same result.
func (h *Handler) mintV2Operation(p v2Path, response, metadata map[string]any) operation {
	opName := "projects/" + p.project + "/locations/" + p.location + "/operations/" + gen2OpPrefix + randomToken()

	h.ops.RegisterWithMetadata(opName, response, metadata)

	return operation{Name: opName, Done: true, Response: response, Metadata: metadata}
}

// opKind is the verb and operationType of a gen2 operation.
type opKind struct{ verb, operationType string }

func opCreate() opKind { return opKind{verb: "create", operationType: "CREATE_FUNCTION"} }

func opUpdate() opKind { return opKind{verb: "update", operationType: "UPDATE_FUNCTION"} }

func opDelete() opKind { return opKind{verb: "delete", operationType: "DELETE_FUNCTION"} }

// operationStage is one OperationMetadata.stages entry.
type operationStage struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// operationMetadata builds the v2 OperationMetadata with every deploy stage
// complete. gcloud reads the stages to draw its progress display and fails on
// an operation that has none.
func operationMetadata(p v2Path, fn *gen2Function, kind opKind) map[string]any {
	names := []string{"BUILD", "SERVICE"}
	if fn.EventTrigger != nil {
		names = append(names, "TRIGGER")
	}

	stages := make([]operationStage, 0, len(names))
	for _, n := range names {
		stages = append(stages, operationStage{Name: n, State: "COMPLETE"})
	}

	now := time.Now().UTC().Format(time.RFC3339)

	return map[string]any{
		anyTypeKey:      "type.googleapis.com/google.cloud.functions.v2.OperationMetadata",
		"apiVersion":    "v2",
		"createTime":    now,
		"endTime":       now,
		"target":        p.fullName(),
		"verb":          kind.verb,
		"operationType": kind.operationType,
		"stages":        stages,
	}
}

func (h *Handler) serveV2Operation(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	lro.ServeGet(w, h.ops, "projects/"+p.project+"/locations/"+p.location+"/operations/"+p.name)
}

func (h *Handler) generateUploadURLV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	token, err := newUploadToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "mint upload token: "+err.Error())
		return
	}

	// Stage a slot so a subsequent PUT to the returned URL (handled by the shared
	// v1 uploadSource endpoint) is accepted; gen2 code is not executed, so the
	// staged bytes are only ever consumed to satisfy the upload handshake.
	h.uploads.stage(token, nil)

	uploadURL := requestScheme(r) + "://" + r.Host + pathPrefix + p.project + "/" + locationsSeg + "/" + p.location +
		"/" + functionsSeg + ":" + actionUploadSource + "?token=" + token

	writeJSON(w, http.StatusOK, gen2UploadURLResponse{
		UploadURL: uploadURL,
		StorageSource: &gen2StorageSource{
			Bucket: "gcf-v2-uploads-" + p.project,
			Object: token + ".zip",
		},
	})
}

// generateDownloadURLV2 serves v2 functions:generateDownloadUrl on a named
// function: it returns a URL from which the function's deployed source can be
// downloaded. The function must exist (404 otherwise). gen2 source is only
// staged (not executed) in the emulator, so the URL is synthetic, enough for
// the SDK/gcloud call to succeed and read back a downloadUrl.
func (h *Handler) generateDownloadURLV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	h.mu.RLock()
	ok := h.loadGen2(p.fullName()) != nil
	h.mu.RUnlock()

	if !ok {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "function "+p.name+" not found")
		return
	}

	downloadURL := requestScheme(r) + "://" + r.Host + pathPrefix + p.project + "/" + locationsSeg + "/" + p.location +
		"/" + functionsSeg + "/" + p.name + "/source.zip"

	writeJSON(w, http.StatusOK, gen2DownloadURLResponse{DownloadURL: downloadURL})
}

// mergeGen2 applies a patch body onto the stored function under the update mask.
// A partial buildConfig/serviceConfig patch merges sub-fields rather than
// replacing the whole object, so a mask that touches one sub-field (or omits a
// mask entirely) never wipes the runtime, entryPoint or scaling the client left
// unset.
func mergeGen2(dst, src *gen2Function, mask updateMask) {
	applyMaskedStr(mask, "description", &dst.Description, src.Description)

	if mask.covers("labels") && (mask.explicit() || src.Labels != nil) {
		dst.Labels = src.Labels
	}

	if src.BuildConfig != nil {
		mergeBuildConfig(dst, src.BuildConfig, mask)
	}

	if src.ServiceConfig != nil {
		mergeServiceConfig(dst, src.ServiceConfig, mask)
	}

	if src.EventTrigger != nil && mask.covers("eventTrigger") {
		trigger := ""
		if dst.EventTrigger != nil {
			trigger = dst.EventTrigger.Trigger
		}

		dst.EventTrigger = src.EventTrigger
		dst.EventTrigger.Trigger = trigger
	}
}

// mergeBuildConfig merges the patch buildConfig sub-fields under the mask. The
// build id is output-only (computeGen2Outputs recuts it) and is not merged here.
func mergeBuildConfig(dst *gen2Function, bc *gen2BuildConfig, mask updateMask) {
	if dst.BuildConfig == nil {
		dst.BuildConfig = &gen2BuildConfig{}
	}

	d := dst.BuildConfig
	applyMaskedStr(mask, "buildConfig.runtime", &d.Runtime, bc.Runtime)
	applyMaskedStr(mask, "buildConfig.entryPoint", &d.EntryPoint, bc.EntryPoint)
	applyMaskedStr(mask, "buildConfig.dockerRegistry", &d.DockerRegistry, bc.DockerRegistry)
	applyMaskedStr(mask, "buildConfig.dockerRepository", &d.DockerRepository, bc.DockerRepository)
	applyMaskedStr(mask, "buildConfig.serviceAccount", &d.ServiceAccount, bc.ServiceAccount)
	applyMaskedStr(mask, "buildConfig.workerPool", &d.WorkerPool, bc.WorkerPool)

	if mask.covers("buildConfig.environmentVariables") && (mask.explicit() || bc.EnvironmentVariables != nil) {
		d.EnvironmentVariables = bc.EnvironmentVariables
	}

	if mask.covers("buildConfig.source") && bc.Source != nil {
		d.Source = bc.Source
	}
}

func mergeServiceConfig(dst *gen2Function, sc *gen2ServiceConfig, mask updateMask) {
	if dst.ServiceConfig == nil {
		dst.ServiceConfig = &gen2ServiceConfig{}
	}

	d := dst.ServiceConfig
	resetDefaultCPU(d, sc, mask)
	mergeConnections(d, sc, mask)
	applyMaskedStr(mask, "serviceConfig.serviceAccountEmail", &d.ServiceAccountEmail, sc.ServiceAccountEmail)
	applyMaskedStr(mask, "serviceConfig.availableMemory", &d.AvailableMemory, sc.AvailableMemory)
	applyMaskedStr(mask, "serviceConfig.availableCpu", &d.AvailableCPU, sc.AvailableCPU)
	applyMaskedInt(mask, "serviceConfig.timeoutSeconds", &d.TimeoutSeconds, sc.TimeoutSeconds)
	applyMaskedStr(mask, "serviceConfig.ingressSettings", &d.IngressSettings, sc.IngressSettings)
	applyMaskedInt(mask, "serviceConfig.maxInstanceCount", &d.MaxInstanceCount, sc.MaxInstanceCount)
	applyMaskedInt(mask, "serviceConfig.minInstanceCount", &d.MinInstanceCount, sc.MinInstanceCount)
	applyMaskedInt(mask, "serviceConfig.maxInstanceRequestConcurrency",
		&d.MaxInstanceRequestConcurrency, sc.MaxInstanceRequestConcurrency)

	if mask.covers("serviceConfig.environmentVariables") && (mask.explicit() || sc.EnvironmentVariables != nil) {
		d.EnvironmentVariables = sc.EnvironmentVariables
	}
}

// resetDefaultCPU drops a CPU that was derived from the old memory size when a
// patch changes memory and says nothing about CPU, so it is derived again.
func resetDefaultCPU(dst, src *gen2ServiceConfig, mask updateMask) {
	if src.AvailableMemory == "" || src.AvailableCPU != "" || !mask.covers("serviceConfig.availableMemory") {
		return
	}

	if dst.AvailableCPU == defaultCPUFor(dst.AvailableMemory) {
		dst.AvailableCPU = ""
	}
}

// defaultCPUFor is the CPU a function gets for its memory size when none is
// set, following the memory and CPU tiers Cloud Functions publishes.
func defaultCPUFor(memory string) string {
	size, ok := memoryBytes(memory)
	if !ok {
		return gen2DefaultCPU
	}

	for _, tier := range []struct {
		upTo float64
		cpu  string
	}{
		{150 * mebibyte, "0.083"},
		{300 * mebibyte, gen2DefaultCPU},
		{600 * mebibyte, "0.333"},
		{1100 * mebibyte, "0.583"},
		{2200 * mebibyte, "1"},
		{8800 * mebibyte, "2"},
		{17600 * mebibyte, "4"},
	} {
		if size <= tier.upTo {
			return tier.cpu
		}
	}

	return "8"
}

// memoryBytes parses a Kubernetes memory quantity such as 256M or 1Gi.
func memoryBytes(v string) (float64, bool) {
	cut := strings.IndexFunc(v, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	if cut < 0 {
		cut = len(v)
	}

	units := map[string]float64{"": 1, "k": 1e3, "M": 1e6, "G": 1e9, "Ki": 1 << 10, "Mi": mebibyte, "Gi": 1 << 30}
	unit, known := units[v[cut:]]
	n, err := strconv.ParseFloat(v[:cut], 64)

	return n * unit, known && err == nil
}

// mergeConnections merges the serviceConfig connector and secret fields.
func mergeConnections(dst, src *gen2ServiceConfig, mask updateMask) {
	applyMaskedStr(mask, "serviceConfig.vpcConnector", &dst.VPCConnector, src.VPCConnector)
	applyMaskedStr(mask, "serviceConfig.vpcConnectorEgressSettings",
		&dst.VPCConnectorEgressSettings, src.VPCConnectorEgressSettings)

	if mask.covers("serviceConfig.secretEnvironmentVariables") && (mask.explicit() || src.SecretEnvironmentVariables != nil) {
		dst.SecretEnvironmentVariables = src.SecretEnvironmentVariables
	}

	if mask.covers("serviceConfig.secretVolumes") && (mask.explicit() || src.SecretVolumes != nil) {
		dst.SecretVolumes = src.SecretVolumes
	}
}

// computeGen2Outputs fills the output-only fields real gen2 GCP reconciles a
// function to: identity, ACTIVE state, the Cloud Run-backed serviceConfig (uri,
// service, revision) and buildConfig.build, plus the defaults for unset config.
func computeGen2Outputs(fn *gen2Function, p v2Path, create bool) {
	now := time.Now().UTC().Format(time.RFC3339)

	fn.Name = p.fullName()
	fn.Environment = "GEN_2"
	fn.State = "ACTIVE"
	fn.UpdateTime = now

	if create {
		fn.CreateTime = now
	}

	if fn.BuildConfig == nil {
		fn.BuildConfig = &gen2BuildConfig{}
	}

	if fn.BuildConfig.DockerRegistry == "" {
		fn.BuildConfig.DockerRegistry = defaultDockerRegistry
	}

	fn.BuildConfig.Build = "projects/" + p.project + "/locations/" + p.location + "/builds/" + randomToken()

	if fn.ServiceConfig == nil {
		fn.ServiceConfig = &gen2ServiceConfig{}
	}

	applyServiceConfigDefaults(fn.ServiceConfig, p)

	completeEventTrigger(fn, p)

	// The uri is minted once. With Cloud Run wired the service supplies these.
	sc := fn.ServiceConfig
	sc.Service = "projects/" + p.project + "/locations/" + p.location + "/services/" + runServiceID(p.name)
	sc.Revision = runServiceID(p.name) + "-" + revisionSuffix(fn.revisionSeq)

	if sc.URI == "" || create {
		sc.URI = gen2URI(p)
	}

	fn.URL = sc.URI
}

// completeEventTrigger fills the fields Eventarc reports back on a trigger.
func completeEventTrigger(fn *gen2Function, p v2Path) {
	et := fn.EventTrigger
	if et == nil {
		return
	}

	if et.TriggerRegion == "" {
		et.TriggerRegion = p.location
	}

	if et.ServiceAccountEmail == "" {
		et.ServiceAccountEmail = gen2ServiceAccount(p.project)
	}

	if et.Trigger == "" {
		et.Trigger = "projects/" + p.project + "/locations/" + et.TriggerRegion + "/triggers/" +
			runServiceID(p.name) + "-" + randomToken()[:triggerSuffixLen]
	}
}

func applyServiceConfigDefaults(sc *gen2ServiceConfig, p v2Path) {
	if sc.ServiceAccountEmail == "" {
		sc.ServiceAccountEmail = gen2ServiceAccount(p.project)
	}

	if sc.AvailableMemory == "" {
		sc.AvailableMemory = gen2DefaultMemory
	}

	if sc.AvailableCPU == "" {
		sc.AvailableCPU = defaultCPUFor(sc.AvailableMemory)
	}

	if sc.TimeoutSeconds == 0 {
		sc.TimeoutSeconds = gen2DefaultTimeout
	}

	if sc.IngressSettings == "" {
		sc.IngressSettings = defaultIngress
	}

	if sc.MaxInstanceRequestConcurrency == 0 {
		sc.MaxInstanceRequestConcurrency = gen2DefaultConcurrency
	}

	// Real gen2 defaults allTrafficOnLatestRevision to true, so an unset (nil)
	// value reconciles to true. An explicit client value (true or false) is
	// preserved: false is legitimate (GCF then honors the underlying Cloud Run
	// service's existing traffic split), and clobbering it to true would
	// reintroduce perpetual terraform drift for that config.
	if sc.AllTrafficOnLatestRevision == nil {
		sc.AllTrafficOnLatestRevision = boolPtr(true)
	}
}

func gen2URI(p v2Path) string {
	return "https://" + p.name + "-" + randomToken() + "." + p.location + ".run.app"
}

func revisionSuffix(seq int) string {
	return "000" + strconv.Itoa(seq) + "-" + randomToken()[:3]
}

// resourceAsResponseV2 renders a gen2 function as an LRO response payload with
// the v2 Function type URL.
func resourceAsResponseV2(fn *gen2Function) map[string]any {
	b, err := json.Marshal(fn)
	if err != nil {
		return nil
	}

	out := map[string]any{
		anyTypeKey: "type.googleapis.com/google.cloud.functions.v2.Function",
	}

	var fields map[string]any
	_ = json.Unmarshal(b, &fields)

	for k, v := range fields {
		out[k] = v
	}

	return out
}

// boolPtr returns a pointer to b, for setting *bool fields to an explicit value.
func boolPtr(b bool) *bool {
	return &b
}

// randomToken returns a short random hex string for synthesized ids.
func randomToken() string {
	b := make([]byte, buildIDBytes)
	if _, err := rand.Read(b); err != nil {
		return "0"
	}

	return hex.EncodeToString(b)
}
