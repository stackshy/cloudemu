package kubernetes

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
)

// Verbs of an engine request, as the apiserver names them.
const (
	VerbGet              = "get"
	VerbList             = "list"
	VerbCreate           = "create"
	VerbUpdate           = "update"
	VerbPatch            = "patch"
	VerbDelete           = "delete"
	VerbDeleteCollection = "deletecollection"
	VerbWatch            = "watch"
)

// apiVersionV1 is the version of the core API and of most groups.
const apiVersionV1 = "v1"

// Request is one call on the Kubernetes API. A method with no verb travels
// as its lowercase name, so the 405 the engine answers can name it.
type Request struct {
	Verb                                                   string
	Group, Version, Resource, Subresource, Namespace, Name string
	Options                                                Options
	// PatchType is the media type of a patch body.
	PatchType string
	// Body is the object in JSON, or the patch.
	Body []byte
	// User is the caller's username, which OpenShift's whoami and reviews
	// answer with; "" is OAuthDefaultUser.
	User string

	// review is what the admission webhooks said to the object the request
	// writes (doAdmitted).
	review *admissionReview
}

// Options are the query and body options a request states.
type Options struct {
	// DryRun is the dryRun values; "All" is the only one the apiserver accepts.
	DryRun       []string
	FieldManager string
	Force        bool
	// UserAgent names the manager of an update that states no FieldManager,
	// as the apiserver derives it from the client binary.
	UserAgent string
	// Delete holds the DeleteOptions of a delete, deletecollection or eviction.
	Delete metav1.DeleteOptions
	// DeleteInvalid is set when the server could not read the DeleteOptions.
	// The engine answers it where the apiserver checks a delete's options.
	DeleteInvalid error
	LabelSelector string
	FieldSelector string
	Limit         int
	Continue      string
	// Container names the container of a pods/log request.
	Container string
	// ResourceVersion is the version a watch resumes from; "" and "0" replay
	// the current state first.
	ResourceVersion string
	// SendInitialEvents asks a watch for the current state followed by an
	// annotated bookmark, the WatchList protocol.
	SendInitialEvents bool
	// AllowWatchBookmarks lets a watch send BOOKMARK events.
	AllowWatchBookmarks bool
	// TimeoutSeconds ends a watch after that many seconds. Zero or less means
	// no limit.
	TimeoutSeconds int64
}

// Result is the answer to a request: a typed object, an unstructured object
// or list, a Scale, a Status, a map for an OpenShift virtual resource, or a
// string for a plain-text answer such as a container log. Created marks a new
// object.
type Result struct {
	Object  any
	Created bool
	// Kind is the kind of an object or a list's items that a client may ask to
	// see as a meta.k8s.io Table. It is empty for an answer with no Table form:
	// a write, a scale, a Status or metrics.
	Kind schema.GroupKind
	// At is the cluster's time of the answer, which the ages in a Table are
	// relative to.
	At time.Time
}

// StatusDetails are the details of an engine error, the apiserver's own
// metav1.StatusDetails: the object, its group and kind, and the field causes.
type StatusDetails = metav1.StatusDetails

// Cause is one field-level cause of an engine error.
type Cause = metav1.StatusCause

// do is Do inside the interceptor chain.
func (a *APIServer) do(ctx context.Context, cluster string, req *Request) (*Result, error) {
	s, err := a.cluster(cluster)
	if err != nil {
		return nil, err
	}

	res, err := s.do(ctx, req)
	if err != nil {
		return nil, err
	}

	res.At = s.clock.Now()

	return res, nil
}

// watch is Watch inside the interceptor chain.
func (a *APIServer) watch(ctx context.Context, cluster string, req *Request) (Watch, error) {
	s, err := a.cluster(cluster)
	if err != nil {
		return nil, err
	}

	s.settleVersion()
	s.settle()

	return s.watch(ctx, req)
}

// discovery is Discovery inside the interceptor chain.
func (a *APIServer) discovery(cluster string) (Discovery, error) {
	s, err := a.cluster(cluster)
	if err != nil {
		return Discovery{}, err
	}

	s.settleVersion()
	s.settle()

	return s.discovery(), nil
}

// cluster is the state of a registered cluster, or a NotFound.
func (a *APIServer) cluster(uid string) (*ClusterState, error) {
	s := a.Lookup(uid)
	if s == nil {
		return nil, notFound("unknown cluster " + uid)
	}

	return s, nil
}

// do serves a request. Deletions whose grace period ran out, or whose
// dependents are gone, complete before the request reads and after it writes.
func (s *ClusterState) do(ctx context.Context, req *Request) (*Result, error) {
	s.settleVersion()

	// OpenShift's virtual resources store nothing of their own kind, so they
	// are answered before any check on a resource request.
	if do := s.openShiftVirtual(req); do != nil {
		return do(req)
	}

	if err := validateWriteDryRun(req.Verb, req.Options.DryRun); err != nil {
		return nil, err
	}

	s.settle()

	if req.Verb != VerbGet && req.Verb != VerbList {
		defer s.settle()
	}

	// metrics.k8s.io and SubjectAccessReview store nothing: they are answered
	// before the resource checks, as the aggregated and review APIs are.
	if req.Group == apiGroupMetrics && req.Version == apiVersionMetrics {
		return s.doMetrics(req)
	}

	if req.subjectAccessReview() {
		return s.doSubjectAccessReview(req)
	}

	if err := req.validateDelete(); err != nil {
		return nil, err
	}

	return s.doAdmitted(ctx, req)
}

// validateDelete checks the DeleteOptions of a request that carries them.
func (r *Request) validateDelete() error {
	if !r.deletes() {
		return nil
	}

	if r.Options.DeleteInvalid != nil {
		return r.Options.DeleteInvalid
	}

	return validateDeleteOptions(&r.Options.Delete)
}

// doResource serves a request on a resource or one of its subresources: a
// typed kind through its own handler, a registry-backed kind through the
// generic one.
func (s *ClusterState) doResource(req *Request) (*Result, error) {
	if req.Subresource != "" {
		if st := s.reg.getStore(req.Group, req.Version, req.Resource); st != nil {
			return s.doRegistry(st, req)
		}

		return s.doTypedSubresource(req)
	}

	if do := s.typedDo(req.Resource); do != nil {
		if req.typedDeleteCollection() {
			return deleteTypedCollection(do, req)
		}

		return do(req)
	}

	if st := s.reg.getStore(req.Group, req.Version, req.Resource); st != nil {
		return s.doRegistry(st, req)
	}

	return nil, notFound("resource not implemented: " + req.Resource)
}

// deletes reports whether the request carries DeleteOptions: a delete, a
// deletecollection or an eviction.
func (r *Request) deletes() bool {
	return r.Verb == VerbDelete || r.Verb == VerbDeleteCollection || r.Subresource == subresourceEviction
}

// dryRun reports a server-side dry run, stated in the query or, for a
// delete, in its DeleteOptions.
func (r *Request) dryRun() bool {
	return dryRunAll(r.Options.DryRun) || slices.Contains(r.Options.Delete.DryRun, metav1.DryRunAll)
}

// method is the HTTP method a verb arrives as, for the messages that name it.
func (r *Request) method() string {
	switch r.Verb {
	case VerbGet, VerbList:
		return "GET"
	case VerbCreate:
		return "POST"
	case VerbUpdate:
		return "PUT"
	case VerbPatch:
		return "PATCH"
	case VerbDelete, VerbDeleteCollection:
		return "DELETE"
	default:
		return strings.ToUpper(r.Verb)
	}
}

// decodeObject decodes the JSON body of a request into v.
func decodeObject(body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return badRequest("decode body: " + err.Error())
	}

	return nil
}

// Codes of the Status objects the engine builds itself.
const (
	statusCreated       int32 = 201
	statusForbidden     int32 = 403
	statusGone          int32 = 410
	statusInternalError int32 = 500
)

// statusError is the engine error for an apiserver Status.
func statusError(st *metav1.Status) error {
	e := &cerrors.Error{Code: codeOfStatus(st.Code), Reason: string(st.Reason), Message: st.Message}
	if st.Details != nil {
		e.Details = *st.Details
	}

	return e
}

// codeOfStatus is the cloudemu code the Kubernetes error table maps back to
// an HTTP status.
func codeOfStatus(status int32) cerrors.Code {
	switch status {
	case 400, 405, 410, 422: //nolint:mnd // HTTP statuses the reason picks.
		return cerrors.InvalidArgument
	case 401: //nolint:mnd // HTTP status.
		return cerrors.Unauthenticated
	case 403: //nolint:mnd // HTTP status.
		return cerrors.PermissionDenied
	case 404: //nolint:mnd // HTTP status.
		return cerrors.NotFound
	case 409: //nolint:mnd // HTTP status.
		return cerrors.FailedPrecondition
	case 429: //nolint:mnd // HTTP status.
		return cerrors.Throttled
	case 503: //nolint:mnd // HTTP status.
		return cerrors.Unavailable
	default:
		return cerrors.Internal
	}
}

func notFound(msg string) error {
	return cerrors.NewReason(cerrors.NotFound, string(metav1.StatusReasonNotFound), msg)
}

// objectNotFound is the error of a missing object, with the message and details
// of apimachinery's NewNotFound: configmaps "x" not found.
func objectNotFound(group, plural, name string) error {
	return cerrors.NewReasonf(cerrors.NotFound, string(metav1.StatusReasonNotFound),
		"%s %q not found", qualifiedResource(group, plural), name).
		WithDetails(StatusDetails{Name: name, Group: group, Kind: plural})
}

// objectAlreadyExists is the same for a name that is taken.
func objectAlreadyExists(group, plural, name string) error {
	return cerrors.NewReasonf(cerrors.AlreadyExists, string(metav1.StatusReasonAlreadyExists),
		"%s %q already exists", qualifiedResource(group, plural), name).
		WithDetails(StatusDetails{Name: name, Group: group, Kind: plural})
}

// qualifiedResource names a resource with its group, such as deployments.apps.
func qualifiedResource(group, plural string) string {
	return schema.GroupResource{Group: group, Resource: plural}.String()
}

func badRequest(msg string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, string(metav1.StatusReasonBadRequest), msg)
}

func methodNotAllowed(msg string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, string(metav1.StatusReasonMethodNotAllowed), msg)
}

func conflict(msg string) error {
	return cerrors.NewReason(cerrors.FailedPrecondition, string(metav1.StatusReasonConflict), msg)
}

func expired(msg string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, string(metav1.StatusReasonExpired), msg)
}

// invalid is the 422 the apiserver answers when validation fails.
func invalid(kind, name, msg string, causes []Cause) error {
	return cerrors.NewReason(cerrors.InvalidArgument, string(metav1.StatusReasonInvalid), msg).
		WithDetails(StatusDetails{Kind: kind, Name: name, Causes: causes})
}

// invalidFields answers 422 with one cause per field error, or nil when there
// are none.
func invalidFields(kind, group, name string, errs field.ErrorList) error {
	if len(errs) == 0 {
		return nil
	}

	causes := make([]Cause, 0, len(errs))
	for _, e := range errs {
		causes = append(causes, Cause{
			Type: metav1.CauseType(e.Type), Field: e.Field, Message: e.ErrorBody(),
		})
	}

	return cerrors.NewReasonf(cerrors.InvalidArgument, string(metav1.StatusReasonInvalid),
		"%s %q is invalid: %v", schema.GroupKind{Group: group, Kind: kind}.String(), name, errs.ToAggregate()).
		WithDetails(StatusDetails{Name: name, Group: group, Kind: kind, Causes: causes})
}
