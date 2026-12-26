package cloudfunctions

import (
	"net/http"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	sdrv "github.com/stackshy/cloudemu/v2/services/serverless/driver"
)

// gen2Function is the GCP Cloud Functions gen2 (v2 API) resource shape. gen2 is
// the modern default (functions/apiv2, terraform google_cloudfunctions2_function)
// and is an entirely different resource from v1: the code and its build are
// described by buildConfig, the deployed Cloud Run service by serviceConfig, and
// event-driven functions by eventTrigger.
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
}

type gen2Source struct {
	StorageSource *gen2StorageSource `json:"storageSource,omitempty"`
}

type gen2StorageSource struct {
	Bucket     string `json:"bucket,omitempty"`
	Object     string `json:"object,omitempty"`
	Generation int64  `json:"generation,omitempty"`
}

type gen2ServiceConfig struct {
	Service              string            `json:"service,omitempty"`
	URI                  string            `json:"uri,omitempty"`
	ServiceAccountEmail  string            `json:"serviceAccountEmail,omitempty"`
	AvailableMemory      string            `json:"availableMemory,omitempty"`
	AvailableCPU         string            `json:"availableCpu,omitempty"`
	TimeoutSeconds       int               `json:"timeoutSeconds,omitempty"`
	IngressSettings      string            `json:"ingressSettings,omitempty"`
	EnvironmentVariables map[string]string `json:"environmentVariables,omitempty"`
	Revision             string            `json:"revision,omitempty"`
	MaxInstanceCount     int               `json:"maxInstanceCount,omitempty"`
	MinInstanceCount     int               `json:"minInstanceCount,omitempty"`
	// MaxInstanceRequestConcurrency is the per-instance concurrent-request cap real
	// gen2 defaults to 1; a client (terraform max_instance_request_concurrency) that
	// sets it must read it back, and it must be present on GET so an unset value is
	// the real default rather than a missing field.
	MaxInstanceRequestConcurrency int `json:"maxInstanceRequestConcurrency,omitempty"`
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
	MountPath string              `json:"mountPath,omitempty"`
	ProjectID string              `json:"projectId,omitempty"`
	Secret    string              `json:"secret,omitempty"`
	Versions  []gen2SecretVersion `json:"versions,omitempty"`
}

type gen2SecretVersion struct {
	Version string `json:"version,omitempty"`
	Path    string `json:"path,omitempty"`
}

type gen2EventTrigger struct {
	Trigger             string            `json:"trigger,omitempty"`
	TriggerRegion       string            `json:"triggerRegion,omitempty"`
	EventType           string            `json:"eventType,omitempty"`
	EventFilters        []gen2EventFilter `json:"eventFilters,omitempty"`
	PubsubTopic         string            `json:"pubsubTopic,omitempty"`
	ServiceAccountEmail string            `json:"serviceAccountEmail,omitempty"`
	RetryPolicy         string            `json:"retryPolicy,omitempty"`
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
type v2Path struct {
	project    string
	location   string
	name       string
	action     string
	isRuntimes bool
}

func (p v2Path) fullName() string {
	return "projects/" + p.project + "/locations/" + p.location + "/functions/" + p.name
}

// parseV2Path extracts the components of a v2 URL:
//
//	/v2/projects/{p}/locations/{l}/functions
//	/v2/projects/{p}/locations/{l}/functions/{name}
//	/v2/projects/{p}/locations/{l}/functions/{name}:{action}
//	/v2/projects/{p}/locations/{l}/functions:{action}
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

	fn, err := h.gcp.CreateGen2Function(r.Context(), p.fullName(), body.driver())
	h.writeV2Deploy(w, r, fn, err)
}

// writeV2Deploy answers a finished gen2 create or patch.
func (h *Handler) writeV2Deploy(w http.ResponseWriter, r *http.Request, fn *sdrv.Gen2Function, err error) {
	if err != nil {
		writeDeployErr(w, err)
		return
	}

	response, err := gcprest.TypedAny(gen2FunctionOf(fn), gen2FunctionTypeURL)
	writeOp(w, r, response, err)
}

// writeDeployErr reports a failed deploy. A precondition failure, such as a
// concurrent change to the Cloud Run service, is a 400 like in other Google
// APIs.
func writeDeployErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", cerrors.Message(err))
		return
	}

	writeErr(w, err)
}

func (h *Handler) getV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	if fn := h.findV2(w, r, p); fn != nil {
		writeJSON(w, http.StatusOK, gen2FunctionOf(fn))
	}
}

// findV2 returns the gen2 function p names. It writes the error response and
// returns nil when there is none.
func (h *Handler) findV2(w http.ResponseWriter, r *http.Request, p v2Path) *sdrv.Gen2Function {
	fn, err := h.gcp.GetGen2Function(r.Context(), p.fullName())
	if err != nil {
		writeErr(w, err)
		return nil
	}

	return fn
}

func (h *Handler) listV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	filter, ok := compileFilter(w, r)
	if !ok {
		return
	}

	all, err := h.gcp.ListGen2Functions(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	var fns []gen2Function

	for i := range all {
		if fn := gen2FunctionOf(&all[i]); inListScope(fn.Name, p) && filter.Match(*fn) {
			fns = append(fns, *fn)
		}
	}

	page, next := paginate(len(fns), r.URL.Query())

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

	fn, err := h.gcp.UpdateGen2Function(r.Context(), p.fullName(), body.driver(), parseUpdateMask(r.URL.Query()))
	h.writeV2Deploy(w, r, fn, err)
}

func (h *Handler) deleteV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	key := p.fullName()

	fn, err := h.gcp.DeleteGen2Function(r.Context(), key)
	if err != nil {
		writeErr(w, err)
		return
	}

	gcpiam.DeletePolicies(r.Context(), h.iam, key)

	if fn.ServiceConfig != nil && fn.ServiceConfig.Service != "" {
		gcpiam.DeletePolicies(r.Context(), h.iam, fn.ServiceConfig.Service)
	}

	writeOp(w, r, opmeta.Empty(), nil)
}

func (h *Handler) generateUploadURLV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	uploadURL, token, ok := h.mintUploadURL(w, r, p.project, p.location)
	if !ok {
		return
	}

	writeJSON(w, http.StatusOK, gen2UploadURLResponse{
		UploadURL: uploadURL,
		StorageSource: &gen2StorageSource{
			Bucket: sdrv.Gen2UploadBucketPrefix + p.project,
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

	if h.findV2(w, r, p) == nil {
		return
	}

	downloadURL := requestScheme(r) + "://" + r.Host + pathPrefix + p.project + "/" + locationsSeg + "/" + p.location +
		"/" + functionsSeg + "/" + p.name + "/source.zip"

	writeJSON(w, http.StatusOK, gen2DownloadURLResponse{DownloadURL: downloadURL})
}

// driver translates a create or patch body. Output-only fields a client sends
// back are dropped.
func (fn *gen2Function) driver() sdrv.Gen2Function {
	out := sdrv.Gen2Function{Description: fn.Description, KMSKeyName: fn.KMSKeyName, Labels: fn.Labels}

	if bc := fn.BuildConfig; bc != nil {
		out.BuildConfig = &sdrv.Gen2BuildConfig{
			Runtime: bc.Runtime, EntryPoint: bc.EntryPoint, DockerRegistry: bc.DockerRegistry,
			DockerRepository: bc.DockerRepository, EnvironmentVariables: bc.EnvironmentVariables,
			ServiceAccount: bc.ServiceAccount, WorkerPool: bc.WorkerPool,
		}

		if bc.Source != nil {
			out.BuildConfig.Source = &sdrv.Gen2Source{StorageSource: (*sdrv.Gen2StorageSource)(bc.Source.StorageSource)}
		}
	}

	out.ServiceConfig = fn.ServiceConfig.driver()

	if et := fn.EventTrigger; et != nil {
		out.EventTrigger = &sdrv.Gen2EventTrigger{
			Trigger: et.Trigger, TriggerRegion: et.TriggerRegion, EventType: et.EventType,
			EventFilters: convertAll(et.EventFilters, func(f gen2EventFilter) sdrv.Gen2EventFilter { return sdrv.Gen2EventFilter(f) }),
			PubsubTopic:  et.PubsubTopic, ServiceAccountEmail: et.ServiceAccountEmail, RetryPolicy: et.RetryPolicy,
		}
	}

	return out
}

func (sc *gen2ServiceConfig) driver() *sdrv.Gen2ServiceConfig {
	if sc == nil {
		return nil
	}

	return &sdrv.Gen2ServiceConfig{
		ServiceAccountEmail:           sc.ServiceAccountEmail,
		AvailableMemory:               sc.AvailableMemory,
		AvailableCPU:                  sc.AvailableCPU,
		TimeoutSeconds:                sc.TimeoutSeconds,
		IngressSettings:               sc.IngressSettings,
		EnvironmentVariables:          sc.EnvironmentVariables,
		MaxInstanceCount:              sc.MaxInstanceCount,
		MinInstanceCount:              sc.MinInstanceCount,
		MaxInstanceRequestConcurrency: sc.MaxInstanceRequestConcurrency,
		AllTrafficOnLatestRevision:    sc.AllTrafficOnLatestRevision,
		SecretEnvironmentVariables: convertAll(sc.SecretEnvironmentVariables,
			func(e gen2SecretEnv) sdrv.Gen2SecretEnv { return sdrv.Gen2SecretEnv(e) }),
		SecretVolumes: convertAll(sc.SecretVolumes, func(v gen2SecretVolume) sdrv.Gen2SecretVolume {
			return sdrv.Gen2SecretVolume{
				MountPath: v.MountPath, ProjectID: v.ProjectID, Secret: v.Secret,
				Versions: convertAll(v.Versions, func(f gen2SecretVersion) sdrv.Gen2SecretVersion { return sdrv.Gen2SecretVersion(f) }),
			}
		}),
		VPCConnector:               sc.VPCConnector,
		VPCConnectorEgressSettings: sc.VPCConnectorEgressSettings,
	}
}

// gen2FunctionOf renders the v2 resource of a function.
func gen2FunctionOf(fn *sdrv.Gen2Function) *gen2Function {
	out := &gen2Function{
		Name: fn.Name, Environment: fn.Environment, Description: fn.Description, State: fn.State, URL: fn.URL,
		UpdateTime: fn.UpdateTime.UTC().Format(time.RFC3339), CreateTime: fn.CreateTime.UTC().Format(time.RFC3339),
		Labels: fn.Labels, KMSKeyName: fn.KMSKeyName, ServiceConfig: gen2ServiceConfigOf(fn.ServiceConfig),
	}

	if bc := fn.BuildConfig; bc != nil {
		out.BuildConfig = &gen2BuildConfig{
			Build: bc.Build, Runtime: bc.Runtime, EntryPoint: bc.EntryPoint, DockerRegistry: bc.DockerRegistry,
			DockerRepository: bc.DockerRepository, EnvironmentVariables: bc.EnvironmentVariables,
			ServiceAccount: bc.ServiceAccount, WorkerPool: bc.WorkerPool,
		}

		if bc.Source != nil {
			out.BuildConfig.Source = &gen2Source{StorageSource: (*gen2StorageSource)(bc.Source.StorageSource)}
		}
	}

	if et := fn.EventTrigger; et != nil {
		out.EventTrigger = &gen2EventTrigger{
			Trigger: et.Trigger, TriggerRegion: et.TriggerRegion, EventType: et.EventType,
			EventFilters: convertAll(et.EventFilters, func(f sdrv.Gen2EventFilter) gen2EventFilter { return gen2EventFilter(f) }),
			PubsubTopic:  et.PubsubTopic, ServiceAccountEmail: et.ServiceAccountEmail, RetryPolicy: et.RetryPolicy,
		}
	}

	return out
}

func gen2ServiceConfigOf(sc *sdrv.Gen2ServiceConfig) *gen2ServiceConfig {
	if sc == nil {
		return nil
	}

	return &gen2ServiceConfig{
		Service:                       sc.Service,
		URI:                           sc.URI,
		ServiceAccountEmail:           sc.ServiceAccountEmail,
		AvailableMemory:               sc.AvailableMemory,
		AvailableCPU:                  sc.AvailableCPU,
		TimeoutSeconds:                sc.TimeoutSeconds,
		IngressSettings:               sc.IngressSettings,
		EnvironmentVariables:          sc.EnvironmentVariables,
		Revision:                      sc.Revision,
		MaxInstanceCount:              sc.MaxInstanceCount,
		MinInstanceCount:              sc.MinInstanceCount,
		MaxInstanceRequestConcurrency: sc.MaxInstanceRequestConcurrency,
		AllTrafficOnLatestRevision:    sc.AllTrafficOnLatestRevision,
		SecretEnvironmentVariables: convertAll(sc.SecretEnvironmentVariables,
			func(e sdrv.Gen2SecretEnv) gen2SecretEnv { return gen2SecretEnv(e) }),
		SecretVolumes: convertAll(sc.SecretVolumes, func(v sdrv.Gen2SecretVolume) gen2SecretVolume {
			return gen2SecretVolume{
				MountPath: v.MountPath, ProjectID: v.ProjectID, Secret: v.Secret,
				Versions: convertAll(v.Versions, func(f sdrv.Gen2SecretVersion) gen2SecretVersion { return gen2SecretVersion(f) }),
			}
		}),
		VPCConnector:               sc.VPCConnector,
		VPCConnectorEgressSettings: sc.VPCConnectorEgressSettings,
	}
}

// convertAll converts every element of in. An unset list stays unset.
func convertAll[A, B any](in []A, convert func(A) B) []B {
	if in == nil {
		return nil
	}

	out := make([]B, len(in))
	for i := range in {
		out[i] = convert(in[i])
	}

	return out
}
