package cloudfunctions

import (
	"net/http"
	"slices"
	"strings"
	"time"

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

	InvertRegex bool `json:"invertRegex,omitempty"`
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

// downloadURLResponse is the body of the v1 and v2 functions:generateDownloadUrl.
type downloadURLResponse struct {
	DownloadURL string `json:"downloadUrl"`
}

// v2Path holds the parsed components of a /v2/projects/... Cloud Functions URL.
type v2Path struct {
	project     string
	location    string
	name        string
	action      string
	isRuntimes  bool
	isLocations bool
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

	if isLocationsList(parts) {
		return v2Path{project: parts[idxProject], isLocations: true}, true
	}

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

	if p.isLocations {
		h.listLocations(w, r, p.project, environmentGen2)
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
	if !decodeJSON(w, r, &body, msgGen2Function) {
		return
	}

	parent := "projects/" + p.project + "/locations/" + p.location

	name, err := h.gcp.NewFunctionID(parent, body.Name, r.URL.Query().Get("functionId"), sdrv.FunctionGen2)
	if err != nil {
		writeErr(w, err)
		return
	}

	p.name = name
	fn, err := h.gcp.CreateGen2Function(r.Context(), p.fullName(), body.driver())
	writeV2Deploy(w, r, fn, err)
}

// writeV2Deploy answers a finished gen2 create or patch.
func writeV2Deploy(w http.ResponseWriter, r *http.Request, fn *sdrv.Gen2Function, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}

	response, err := gcprest.TypedAny(gen2FunctionOf(fn), gen2FunctionTypeURL)
	writeOp(w, r, response, err)
}

func (h *Handler) getV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	fn, err := h.functionForV2(r.Context(), p)
	if err == nil && fn.Environment == environmentGen1 {
		err = h.gcp.CheckFunctionRevision(p.fullName(), r.URL.Query().Get("revision"), orEmpty(fn.ServiceConfig).Revision)
	}

	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, fn)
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

	order, err := h.parseOrderBy(r.URL.Query().Get("orderBy"))
	if err != nil {
		writeErr(w, err)
		return
	}

	fns, err := h.gen1ListForV2(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}

	all, err := h.gcp.ListGen2Functions(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	for i := range all {
		if fn := gen2FunctionOf(&all[i]); inListScope(fn.Name, p) {
			fns = append(fns, *fn)
		}
	}

	fns = slices.DeleteFunc(fns, func(fn gen2Function) bool { return !filter.Match(fn) })
	sortFunctions(fns, order)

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
	if !decodeJSON(w, r, &body, msgGen2Function) {
		return
	}

	fn, err := h.gcp.UpdateGen2Function(r.Context(), p.fullName(), body.driver(), parseUpdateMask(r.URL.Query()))
	writeV2Deploy(w, r, fn, err)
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

	writeOp(w, r, gcprest.EmptyAny(), nil)
}

func (h *Handler) generateUploadURLV2(w http.ResponseWriter, r *http.Request, p v2Path) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}

	token, source, err := h.gcp.GenerateGen2UploadURL(r.Context(), p.project)
	if err != nil {
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, gen2UploadURLResponse{
		UploadURL:     sourcePutURL(r, p.project, p.location, token),
		StorageSource: storageSourceOf(&source),
	})
}

// emptyMessage is a message without fields when set, and nil otherwise.
func emptyMessage(set bool) *struct{} {
	if !set {
		return nil
	}

	return &struct{}{}
}

// driver translates a create or patch body. Output-only fields a client sends
// back are dropped.
func (fn *gen2Function) driver() sdrv.Gen2Function {
	out := sdrv.Gen2Function{Description: fn.Description, KMSKeyName: fn.KMSKeyName, Labels: fn.Labels}

	if bc := fn.BuildConfig; bc != nil {
		out.BuildConfig = &sdrv.Gen2BuildConfig{
			Runtime: bc.Runtime, EntryPoint: bc.EntryPoint, DockerRegistry: bc.DockerRegistry,
			DockerRepository: bc.DockerRepository, EnvironmentVariables: bc.EnvironmentVariables,
			ServiceAccount: bc.ServiceAccount, WorkerPool: bc.WorkerPool, SourceToken: bc.SourceToken,
			AutomaticUpdatePolicy: bc.AutomaticUpdatePolicy != nil, OnDeployUpdatePolicy: bc.OnDeployUpdatePolicy != nil,
			Source: bc.Source.driver(),
		}
	}

	out.ServiceConfig = fn.ServiceConfig.driver()

	if et := fn.EventTrigger; et != nil {
		out.EventTrigger = &sdrv.Gen2EventTrigger{
			Trigger: et.Trigger, TriggerRegion: et.TriggerRegion, EventType: et.EventType,
			EventFilters: convertAll(et.EventFilters, func(f gen2EventFilter) sdrv.Gen2EventFilter { return sdrv.Gen2EventFilter(f) }),
			PubsubTopic:  et.PubsubTopic, ServiceAccountEmail: et.ServiceAccountEmail, RetryPolicy: et.RetryPolicy,
			Service: et.Service, Channel: et.Channel,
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
		TimeoutSeconds:                int(sc.TimeoutSeconds),
		IngressSettings:               sc.IngressSettings,
		EnvironmentVariables:          sc.EnvironmentVariables,
		MaxInstanceCount:              int(sc.MaxInstanceCount),
		MinInstanceCount:              int(sc.MinInstanceCount),
		MaxInstanceRequestConcurrency: int(sc.MaxInstanceRequestConcurrency),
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
		BinaryAuthorizationPolicy:  sc.BinaryAuthorizationPolicy,
		SecurityLevel:              sc.SecurityLevel,
		DirectVPCEgress:            sc.DirectVPCEgress,
		DirectVPCNetworkInterface: convertAll(sc.DirectVPCNetworkInterface,
			func(n gen2NetworkInterface) sdrv.Gen2NetworkInterface { return sdrv.Gen2NetworkInterface(n) }),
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
			ServiceAccount: bc.ServiceAccount, WorkerPool: bc.WorkerPool, SourceToken: bc.SourceToken,
			AutomaticUpdatePolicy: emptyMessage(bc.AutomaticUpdatePolicy), OnDeployUpdatePolicy: emptyMessage(bc.OnDeployUpdatePolicy),
			Source: gen2SourceOf(bc.Source),
		}
	}

	if et := fn.EventTrigger; et != nil {
		out.EventTrigger = &gen2EventTrigger{
			Trigger: et.Trigger, TriggerRegion: et.TriggerRegion, EventType: et.EventType,
			EventFilters: convertAll(et.EventFilters, func(f sdrv.Gen2EventFilter) gen2EventFilter { return gen2EventFilter(f) }),
			PubsubTopic:  et.PubsubTopic, ServiceAccountEmail: et.ServiceAccountEmail, RetryPolicy: et.RetryPolicy,
			Service: et.Service, Channel: et.Channel,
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
		TimeoutSeconds:                int32Field(sc.TimeoutSeconds),
		IngressSettings:               sc.IngressSettings,
		EnvironmentVariables:          sc.EnvironmentVariables,
		Revision:                      sc.Revision,
		MaxInstanceCount:              int32Field(sc.MaxInstanceCount),
		MinInstanceCount:              int32Field(sc.MinInstanceCount),
		MaxInstanceRequestConcurrency: int32Field(sc.MaxInstanceRequestConcurrency),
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
		BinaryAuthorizationPolicy:  sc.BinaryAuthorizationPolicy,
		SecurityLevel:              sc.SecurityLevel,
		DirectVPCEgress:            sc.DirectVPCEgress,
		DirectVPCNetworkInterface: convertAll(sc.DirectVPCNetworkInterface,
			func(n sdrv.Gen2NetworkInterface) gen2NetworkInterface { return gen2NetworkInterface(n) }),
	}
}

// driver translates buildConfig.source.
func (s *gen2Source) driver() *sdrv.Gen2Source {
	if s == nil {
		return nil
	}

	out := &sdrv.Gen2Source{RepoSource: (*sdrv.Gen2RepoSource)(s.RepoSource), GitURI: s.GitURI}

	if ss := s.StorageSource; ss != nil {
		out.StorageSource = &sdrv.Gen2StorageSource{
			Bucket: ss.Bucket, Object: ss.Object, Generation: int64(ss.Generation), SourceUploadURL: ss.SourceUploadURL,
		}
	}

	return out
}

func gen2SourceOf(s *sdrv.Gen2Source) *gen2Source {
	if s == nil {
		return nil
	}

	out := &gen2Source{RepoSource: (*gen2RepoSource)(s.RepoSource), GitURI: s.GitURI}

	if s.StorageSource != nil {
		out.StorageSource = storageSourceOf(s.StorageSource)
	}

	return out
}

func storageSourceOf(s *sdrv.Gen2StorageSource) *gen2StorageSource {
	return &gen2StorageSource{
		Bucket: s.Bucket, Object: s.Object, Generation: int64Field(s.Generation), SourceUploadURL: s.SourceUploadURL,
	}
}

// boolPtr returns a pointer to b, for setting *bool fields to an explicit value.
func boolPtr(b bool) *bool {
	return &b
}

// orEmpty returns p, or a new zero value when p is nil.
func orEmpty[T any](p *T) *T {
	if p == nil {
		return new(T)
	}

	return p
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
