package eventarc

import (
	"net/http"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

const (
	providersSeg        = "providers"
	verbListEnrollments = "listEnrollments"
	typeURLPrefix       = "type.googleapis.com/google.cloud.eventarc.v1."
	maxPageSize         = 1000
)

// resourceType is the wire shape of one collection: the protobuf message an
// operation resolves to and the parameter naming a new resource.
type resourceType struct {
	message string
	idParam string
}

func resourceTypeOf(kind string) (resourceType, bool) {
	switch kind {
	case ebdriver.EventarcChannel:
		return resourceType{"Channel", "channelId"}, true
	case ebdriver.EventarcChannelConnection:
		return resourceType{"ChannelConnection", "channelConnectionId"}, true
	case ebdriver.EventarcGoogleChannelConfig:
		return resourceType{message: "GoogleChannelConfig"}, true
	case ebdriver.EventarcMessageBus:
		return resourceType{"MessageBus", "messageBusId"}, true
	case ebdriver.EventarcEnrollment:
		return resourceType{"Enrollment", "enrollmentId"}, true
	case ebdriver.EventarcPipeline:
		return resourceType{"Pipeline", "pipelineId"}, true
	case ebdriver.EventarcGoogleAPISource:
		return resourceType{"GoogleApiSource", "googleApiSourceId"}, true
	}

	return resourceType{}, false
}

func (h *Handler) serveResource(w http.ResponseWriter, r *http.Request, rt *route) {
	if rt.collection == providersSeg {
		h.serveProviders(w, r, rt)
		return
	}

	switch {
	case rt.verb != "":
		h.serveResourceVerb(w, r, rt)
	case rt.collection == ebdriver.EventarcGoogleChannelConfig:
		h.serveGoogleChannelConfig(w, r, rt)
	default:
		serveCRUD(w, r, rt, crud{
			list: h.listResources, create: h.createResource, get: h.getResource,
			patch: h.patchResource, del: h.deleteResource,
		})
	}
}

type handlerFunc func(w http.ResponseWriter, r *http.Request, rt *route)

// crud holds the standard methods of one collection.
type crud struct {
	list, create, get, patch, del handlerFunc
}

// serveCRUD dispatches a collection or resource request to its standard method.
func serveCRUD(w http.ResponseWriter, r *http.Request, rt *route, c crud) {
	var fn handlerFunc

	if rt.id == "" {
		fn = map[string]handlerFunc{http.MethodGet: c.list, http.MethodPost: c.create}[r.Method]
	} else {
		fn = map[string]handlerFunc{http.MethodGet: c.get, http.MethodPatch: c.patch, http.MethodDelete: c.del}[r.Method]
	}

	if fn == nil {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported "+rt.collection+" operation")
		return
	}

	fn(w, r, rt)
}

func (rt *route) ref() ebdriver.EventarcRef {
	return ebdriver.EventarcRef{Project: rt.project, Location: rt.location, Kind: rt.collection, ID: rt.id}
}

func (h *Handler) serveResourceVerb(w http.ResponseWriter, r *http.Request, rt *route) {
	if _, err := h.resources.GetEventarcResource(r.Context(), rt.ref()); err != nil {
		writeCErr(w, err)
		return
	}

	switch {
	case gcpiam.IsVerb(rt.verb):
		gcpiam.Serve(w, r, rt.verb, rt.ref().Name(), h.iam)
	case rt.verb == verbListEnrollments && rt.collection == ebdriver.EventarcMessageBus && r.Method == http.MethodGet:
		h.listBusEnrollments(w, r, rt)
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported method "+rt.verb)
	}
}

func (h *Handler) listBusEnrollments(w http.ResponseWriter, r *http.Request, rt *route) {
	all, err := h.resources.ListEventarcResources(r.Context(), ebdriver.EventarcRef{
		Project: rt.project, Location: rt.location, Kind: ebdriver.EventarcEnrollment,
	})
	if err != nil {
		writeCErr(w, err)
		return
	}

	names := []string{}

	for i := range all {
		if all[i].Spec["messageBus"] == rt.ref().Name() {
			names = append(names, all[i].Ref.Name())
		}
	}

	writePage(w, r, "enrollments", names, func(a, b string) bool { return a < b })
}

// writePage writes one page of items, already ordered by less, under key.
func writePage[T any](w http.ResponseWriter, r *http.Request, key string, items []T, less func(a, b T) bool) {
	page, err := pagination.PaginateSorted(items, less, r.URL.Query().Get("pageToken"), pageSize(r, maxPageSize))
	if err != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid pageToken")
		return
	}

	out := map[string]any{key: page.Items}
	if page.NextPageToken != "" {
		out["nextPageToken"] = page.NextPageToken
	}

	gcprest.WriteJSON(w, http.StatusOK, out)
}

// outputFields are the output-only fields of a resource. A channel
// connection's activationToken is the exception: it is input only.
func outputFields(res *ebdriver.EventarcResource) map[string]string {
	return map[string]string{
		"uid": res.UID, "etag": res.Etag, "createTime": res.CreateTime, "updateTime": res.UpdateTime,
		"state": res.State, "activationToken": res.ActivationToken, "pubsubTopic": res.PubsubTopic,
	}
}

// resourceJSON renders a resource under its Eventarc v1 field names.
func resourceJSON(res *ebdriver.EventarcResource) map[string]any {
	out := make(map[string]any, len(res.Spec))
	for k, v := range res.Spec {
		out[k] = v
	}

	out["name"] = res.Ref.Name()

	for k, v := range outputFields(res) {
		if v != "" {
			out[k] = v
		}
	}

	return out
}

// decodeSpec reads a request body and drops the output-only fields.
func decodeSpec(w http.ResponseWriter, r *http.Request, kind string) (map[string]any, bool) {
	spec := map[string]any{}
	if !gcprest.DecodeJSON(w, r, &spec) {
		return nil, false
	}

	token, hasToken := spec["activationToken"]

	for f := range outputFields(&ebdriver.EventarcResource{}) {
		delete(spec, f)
	}

	delete(spec, "name")
	delete(spec, "satisfiesPzs")

	if hasToken && kind == ebdriver.EventarcChannelConnection {
		spec["activationToken"] = token
	}

	return spec, true
}

func (h *Handler) listResources(w http.ResponseWriter, r *http.Request, rt *route) {
	all, err := h.resources.ListEventarcResources(r.Context(), rt.ref())
	if err != nil {
		writeCErr(w, err)
		return
	}

	items := make([]map[string]any, 0, len(all))
	for i := range all {
		items = append(items, resourceJSON(&all[i]))
	}

	writePage(w, r, rt.collection, items, func(a, b map[string]any) bool {
		x, _ := a["name"].(string)
		y, _ := b["name"].(string)

		return x < y
	})
}

func (h *Handler) getResource(w http.ResponseWriter, r *http.Request, rt *route) {
	res, err := h.resources.GetEventarcResource(r.Context(), rt.ref())
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, resourceJSON(res))
}

func (h *Handler) createResource(w http.ResponseWriter, r *http.Request, rt *route) {
	typ, _ := resourceTypeOf(rt.collection)

	rt.id = r.URL.Query().Get(typ.idParam)
	if rt.id == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", typ.idParam+" is required")
		return
	}

	spec, ok := decodeSpec(w, r, rt.collection)
	if !ok {
		return
	}

	validateOnly := isTrue(r, "validateOnly")

	res, err := h.resources.CreateEventarcResource(r.Context(), rt.ref(), spec, validateOnly)
	if err != nil {
		writeCErr(w, err)
		return
	}

	if !validateOnly && res.PubsubTopic != "" && h.transport != nil {
		if err := h.transport.CreateManagedTopic(r.Context(), res.PubsubTopic); err != nil {
			_, _ = h.resources.DeleteEventarcResource(r.Context(), rt.ref(), "", false)

			writeCErr(w, err)

			return
		}
	}

	h.writeResourceOp(w, rt, "create", res)
}

func (h *Handler) writeResourceOp(w http.ResponseWriter, rt *route, verb string, res *ebdriver.EventarcResource) {
	typ, _ := resourceTypeOf(rt.collection)

	gcprest.WriteJSON(w, http.StatusOK, h.doneOperation(rt, res.Ref.Name(), verb,
		typedResponse(typeURLPrefix+typ.message, resourceJSON(res))))
}

func (h *Handler) patchResource(w http.ResponseWriter, r *http.Request, rt *route) {
	spec, ok := decodeSpec(w, r, rt.collection)
	if !ok {
		return
	}

	validateOnly := isTrue(r, "validateOnly")
	mask := maskFields(r.URL.Query().Get("updateMask"))

	res, err := h.resources.UpdateEventarcResource(r.Context(), rt.ref(), spec, mask, validateOnly)
	if cerrors.IsNotFound(err) && isTrue(r, "allowMissing") {
		res, err = h.resources.CreateEventarcResource(r.Context(), rt.ref(), spec, validateOnly)
	}

	if err != nil {
		writeCErr(w, err)
		return
	}

	h.writeResourceOp(w, rt, "update", res)
}

func (h *Handler) deleteResource(w http.ResponseWriter, r *http.Request, rt *route) {
	validateOnly := isTrue(r, "validateOnly")

	res, err := h.resources.DeleteEventarcResource(r.Context(), rt.ref(), r.URL.Query().Get("etag"), validateOnly)
	if cerrors.IsNotFound(err) && isTrue(r, "allowMissing") {
		res, err = &ebdriver.EventarcResource{Ref: rt.ref()}, nil
	}

	if err != nil {
		writeCErr(w, err)
		return
	}

	if !validateOnly {
		gcpiam.DeletePolicies(r.Context(), h.iam, rt.ref().Name())

		if res.PubsubTopic != "" && h.transport != nil {
			h.transport.DeleteManagedTopic(r.Context(), res.PubsubTopic)
		}
	}

	h.writeResourceOp(w, rt, "delete", res)
}

func (h *Handler) serveGoogleChannelConfig(w http.ResponseWriter, r *http.Request, rt *route) {
	switch r.Method {
	case http.MethodGet:
		h.getResource(w, r, rt)
	case http.MethodPatch:
		spec, ok := decodeSpec(w, r, rt.collection)
		if !ok {
			return
		}

		res, err := h.resources.UpdateEventarcResource(r.Context(), rt.ref(), spec,
			maskFields(r.URL.Query().Get("updateMask")), false)
		if err != nil {
			writeCErr(w, err)
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, resourceJSON(res))
	default:
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported googleChannelConfig operation")
	}
}

func (h *Handler) serveProviders(w http.ResponseWriter, r *http.Request, rt *route) {
	if r.Method != http.MethodGet || rt.verb != "" {
		gcprest.WriteError(w, http.StatusNotFound, "notFound", "unsupported providers operation")
		return
	}

	base := "projects/" + rt.project + "/locations/" + rt.location + "/providers/"
	all := h.resources.EventarcProviders(r.Context())

	if rt.id != "" {
		i := slices.IndexFunc(all, func(p ebdriver.EventarcProvider) bool { return p.ID == rt.id })
		if i < 0 {
			gcprest.WriteError(w, http.StatusNotFound, "notFound", "Resource '"+base+rt.id+"' was not found")
			return
		}

		gcprest.WriteJSON(w, http.StatusOK, toProviderJSON(base, &all[i]))

		return
	}

	items := make([]providerJSON, 0, len(all))
	for i := range all {
		items = append(items, toProviderJSON(base, &all[i]))
	}

	writePage(w, r, providersSeg, items, func(a, b providerJSON) bool { return a.Name < b.Name })
}

// maskFields splits an updateMask into field names, accepting snake_case paths.
func maskFields(raw string) []string {
	var out []string

	for _, f := range strings.Split(raw, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, camelCase(f))
		}
	}

	return out
}

func camelCase(path string) string {
	if !strings.Contains(path, "_") {
		return path
	}

	parts := strings.Split(path, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}

	return strings.Join(parts, "")
}

func isTrue(r *http.Request, param string) bool {
	return r.URL.Query().Get(param) == "true"
}
