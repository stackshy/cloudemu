package eventarc

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	eaprov "github.com/stackshy/cloudemu/v2/providers/gcp/eventarc"
	"github.com/stackshy/cloudemu/v2/server/gcp/opmeta"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// Trigger request limits.
const (
	maxEventFilters = 32
	maxLabels       = 64
)

const defaultContentType = "application/json"

// triggerBusName is the backing event bus of a project's location. Triggers
// persisted before buses were per project live on the location-only name.
func (h *Handler) busFor(ctx context.Context, project, location string) string {
	legacy := "eventarc-" + location
	if info, err := h.bus.GetEventBus(ctx, legacy); err == nil && info.Scope.Project == project {
		return legacy
	}

	return legacy + "." + project
}

// rule returns the stored trigger, reporting a missing one under its own name.
func (h *Handler) rule(ctx context.Context, rt *route) (*ebdriver.Rule, error) {
	rule, err := h.bus.GetRule(ctx, h.busFor(ctx, rt.project, rt.location), rt.id)
	if cerrors.IsNotFound(err) {
		return nil, cerrors.Newf(cerrors.NotFound, "Resource '%s' was not found",
			triggerResourceName(rt.project, rt.location, rt.id))
	}

	return rule, err
}

func (h *Handler) createTrigger(w http.ResponseWriter, r *http.Request, rt *route) {
	triggerID := r.URL.Query().Get("triggerId")
	if triggerID == "" {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "triggerId is required")
		return
	}

	var body triggerJSON
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	rt.id = triggerID
	h.create(w, r, rt, &body)
}

// create admits and stores a new trigger, for Create and for a Patch with
// allowMissing.
func (h *Handler) create(w http.ResponseWriter, r *http.Request, rt *route, body *triggerJSON) {
	ctx := r.Context()
	name := triggerResourceName(rt.project, rt.location, rt.id)

	target, err := h.admit(ctx, rt, body)
	if err != nil {
		writeCErr(w, err)
		return
	}

	// The provider decides a race between two creates. This check gives an
	// existing trigger precedence over a bad transport, also with validateOnly.
	if _, getErr := h.rule(ctx, rt); getErr == nil {
		gcprest.WriteCErr(w, triggerExists(name))
		return
	}

	meta, err := h.newMeta(ctx, rt, body)
	if err != nil {
		writeCErr(w, err)
		return
	}

	rule := &ebdriver.Rule{
		Name:         rt.id,
		EventBus:     h.busFor(ctx, rt.project, rt.location),
		EventPattern: encodeEventPattern(body.EventFilters),
		Description:  encodeTriggerMeta(&meta),
		Targets:      []ebdriver.Target{target},
		CreatedAt:    meta.UpdateTime,
	}

	rule, err = h.store(ctx, rt, rule, &meta, isTrue(r, "validateOnly"))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeTriggerOp(w, r, rt, rule)
}

func triggerExists(name string) error {
	return cerrors.Newf(cerrors.AlreadyExists, "Resource '%s' already exists", name)
}

// store persists a new trigger. The provider creates its transport once the
// name is taken and removes the trigger when that fails, so a failed Create
// leaves nothing behind.
func (h *Handler) store(
	ctx context.Context, rt *route, rule *ebdriver.Rule, meta *triggerMeta, validateOnly bool,
) (*ebdriver.Rule, error) {
	if h.triggers == nil {
		return nil, errNoTriggers()
	}

	if validateOnly {
		return h.triggers.PutEventarcTrigger(ctx, ebdriver.EventarcTriggerWrite{
			Ref: rt.ref(), Verb: "create", Rule: *rule, ValidateOnly: true,
		})
	}

	if err := h.ensureBus(ctx, rt.project, rule.EventBus); err != nil {
		return nil, err
	}

	var transportErr error

	// The boundary is set here, so the transport is there, or has failed, when
	// done returns.
	scoped, done := lifecycle.Boundary(ctx)
	stored, err := h.triggers.CreateEventarcTrigger(scoped, &ebdriver.EventarcTriggerConfig{
		Ref: rt.ref(),
		Rule: ebdriver.RuleConfig{
			Name: rt.id, EventBus: rule.EventBus, EventPattern: rule.EventPattern, Description: rule.Description,
		},
		Targets: rule.Targets,
		Transport: func(ctx context.Context) error {
			transportErr = h.createTransport(ctx, rt, meta)

			return transportErr
		},
	})

	done()

	switch {
	case cerrors.IsAlreadyExists(err):
		return nil, triggerExists(triggerResourceName(rt.project, rt.location, rt.id))
	case err != nil:
		return nil, err
	case transportErr != nil:
		return nil, transportErr
	}

	return stored, err
}

// errNoTriggers is the answer of a backend that cannot store triggers.
func errNoTriggers() error {
	return cerrors.New(cerrors.Unimplemented, "the event bus backend has no Eventarc triggers")
}

func (h *Handler) createTransport(ctx context.Context, rt *route, meta *triggerMeta) error {
	if h.transport == nil {
		return nil
	}

	if meta.OwnsTopic {
		if err := h.transport.CreateManagedTopic(ctx, meta.Topic); err != nil {
			return err
		}
	}

	err := h.transport.CreateManagedSubscription(ctx, meta.Subscription, meta.Topic,
		triggerResourceName(rt.project, rt.location, rt.id))
	if err != nil && meta.OwnsTopic {
		h.transport.DeleteManagedTopic(ctx, meta.Topic)
	}

	return err
}

// newMeta builds the stored fields of a new trigger, including the names of
// its Pub/Sub transport.
func (h *Handler) newMeta(ctx context.Context, rt *route, body *triggerJSON) (triggerMeta, error) {
	meta := triggerMeta{
		ServiceAccount:       body.ServiceAccount,
		Labels:               body.Labels,
		UID:                  idgen.UUID(),
		Channel:              body.Channel,
		EventDataContentType: body.EventDataContentType,
		RetryPolicy:          body.RetryPolicy,
		UpdateTime:           h.clock.Now().UTC().Format(time.RFC3339Nano),
	}

	if meta.EventDataContentType == "" {
		meta.EventDataContentType = defaultContentType
	}

	base := "projects/" + rt.project
	meta.Subscription = base + "/subscriptions/" + eaprov.TransportName(rt.location+"-"+rt.id+"-sub", meta.UID)

	if body.Transport == nil || body.Transport.Pubsub == nil || body.Transport.Pubsub.Topic == "" {
		meta.Topic = base + "/topics/" + eaprov.TransportName(rt.location+"-"+rt.id, meta.UID)
		meta.OwnsTopic = true

		return meta, nil
	}

	meta.Topic = body.Transport.Pubsub.Topic
	if typ, _ := filterValue(body.EventFilters, filterAttrType); typ != eventTypePubsubPublished {
		return meta, cerrors.Newf(cerrors.InvalidArgument,
			"transport.pubsub.topic can only be set for %s triggers", eventTypePubsubPublished)
	}

	if h.transport != nil && !h.transport.TopicExists(ctx, meta.Topic) {
		return meta, cerrors.Newf(cerrors.NotFound, "Resource '%s' was not found", meta.Topic)
	}

	return meta, nil
}

// admit checks a new trigger the way Eventarc does before storing it, and
// returns the driver target its destination folds into. A trigger must route
// somewhere.
func (h *Handler) admit(ctx context.Context, rt *route, body *triggerJSON) (ebdriver.Target, error) {
	var none ebdriver.Target

	if !eaprov.ValidResourceID(rt.id) {
		return none, cerrors.Newf(cerrors.InvalidArgument, "invalid resource id %q", rt.id)
	}

	if msg := validateTrigger(body); msg != "" {
		return none, cerrors.New(cerrors.InvalidArgument, msg)
	}

	if len(body.EventFilters) > maxEventFilters || len(body.Labels) > maxLabels {
		return none, cerrors.New(cerrors.InvalidArgument, "too many eventFilters or labels")
	}

	target, ok := destinationTarget(body.Destination)
	if !ok {
		return none, cerrors.New(cerrors.InvalidArgument, "destination is required")
	}

	if err := h.validateDestination(ctx, body.Destination); err != nil {
		return none, err
	}

	if body.Channel != "" && h.resources != nil {
		return target, h.checkChannel(ctx, body.Channel)
	}

	return target, nil
}

func (h *Handler) checkChannel(ctx context.Context, name string) error {
	// projects/{p}/locations/{l}/channels/{id}
	parts := strings.Split(name, "/")
	if len(parts) != resourceParts || parts[4] != ebdriver.EventarcChannel {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid channel %q", name)
	}

	_, err := h.resources.GetEventarcResource(ctx, ebdriver.EventarcRef{
		Project: parts[1], Location: parts[3], Kind: parts[4], ID: parts[5],
	})

	return err
}

func (h *Handler) getTrigger(w http.ResponseWriter, r *http.Request, rt *route) {
	rule, err := h.rule(r.Context(), rt)
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toTriggerJSON(rt.project, rt.location, rule))
}

func (h *Handler) listTriggers(w http.ResponseWriter, r *http.Request, rt *route) {
	rules, err := h.bus.ListRules(r.Context(), h.busFor(r.Context(), rt.project, rt.location))
	// A location with no triggers has no backing bus yet.
	if err != nil && !cerrors.IsNotFound(err) {
		gcprest.WriteCErr(w, err)
		return
	}

	page, perr := pagination.PaginateSorted(rules,
		func(a, b ebdriver.Rule) bool { return a.Name < b.Name },
		r.URL.Query().Get("pageToken"), pageSize(r, maxTriggerPageSize))
	if perr != nil {
		gcprest.WriteError(w, http.StatusBadRequest, "invalid", "invalid pageToken")
		return
	}

	out := make([]triggerJSON, 0, len(page.Items))
	for i := range page.Items {
		out = append(out, toTriggerJSON(rt.project, rt.location, &page.Items[i]))
	}

	gcprest.WriteJSON(w, http.StatusOK, listTriggersResponse{
		Triggers:      out,
		NextPageToken: page.NextPageToken,
	})
}

const (
	defaultPageSize    = 50
	maxTriggerPageSize = 1000
)

// pageSize reads ?pageSize, clamping to a sane default and ceiling.
func pageSize(r *http.Request, ceiling int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("pageSize"))
	if err != nil || n <= 0 {
		return defaultPageSize
	}

	return min(n, ceiling)
}

// deleteTrigger removes a trigger and its transport. The delete operation
// resolves to the deleted Trigger, so it is read before removal.
func (h *Handler) deleteTrigger(w http.ResponseWriter, r *http.Request, rt *route) {
	name := triggerResourceName(rt.project, rt.location, rt.id)

	existing, err := h.rule(r.Context(), rt)
	if cerrors.IsNotFound(err) && isTrue(r, "allowMissing") {
		opmeta.WriteRecorded(w, r, opmeta.Response(triggerJSON{Name: name}, triggerTypeURL), operationMetadata)

		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if etag := r.URL.Query().Get("etag"); etag != "" && etag != toTriggerJSON(rt.project, rt.location, existing).Etag {
		writeCErr(w, cerrors.Newf(cerrors.FailedPrecondition, "etag mismatch for '%s'", name))
		return
	}

	deleted, err := h.remove(r.Context(), rt, existing.EventBus, isTrue(r, "validateOnly"))
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeTriggerOp(w, r, rt, deleted)
}

func (h *Handler) remove(ctx context.Context, rt *route, bus string, validateOnly bool) (*ebdriver.Rule, error) {
	if h.triggers == nil {
		return nil, errNoTriggers()
	}

	rule, err := h.triggers.DeleteEventarcTrigger(ctx, ebdriver.EventarcTriggerDelete{
		Ref: rt.ref(), EventBus: bus, ValidateOnly: validateOnly,
	})
	if err != nil || validateOnly {
		return rule, err
	}

	gcpiam.DeletePolicies(ctx, h.iam, triggerResourceName(rt.project, rt.location, rt.id))

	meta := decodeTriggerMeta(rule.Description)
	h.deleteTransport(ctx, &meta)

	return rule, nil
}

func (h *Handler) deleteTransport(ctx context.Context, meta *triggerMeta) {
	if h.transport == nil || meta.Subscription == "" {
		return
	}

	h.transport.DeleteManagedSubscription(ctx, meta.Subscription)

	if meta.OwnsTopic {
		h.transport.DeleteManagedTopic(ctx, meta.Topic)
	}
}

// patchTrigger applies an updateTrigger call. Only the paths named in
// ?updateMask change (an empty mask replaces every field present in the body);
// uid, createTime and the transport are preserved.
func (h *Handler) patchTrigger(w http.ResponseWriter, r *http.Request, rt *route) {
	var body triggerJSON
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	existing, err := h.rule(r.Context(), rt)
	if cerrors.IsNotFound(err) && isTrue(r, "allowMissing") {
		h.create(w, r, rt, &body)
		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	name := triggerResourceName(rt.project, rt.location, rt.id)
	cur := toTriggerJSON(rt.project, rt.location, existing)

	if body.Etag != "" && body.Etag != cur.Etag {
		writeCErr(w, cerrors.Newf(cerrors.FailedPrecondition, "etag mismatch for '%s'", name))
		return
	}

	rule, err := h.patched(r.Context(), existing, &cur, &body, maskFields(r.URL.Query().Get("updateMask")))
	if err != nil {
		writeCErr(w, err)
		return
	}

	if h.triggers == nil {
		gcprest.WriteCErr(w, errNoTriggers())
		return
	}

	rule, err = h.triggers.PutEventarcTrigger(r.Context(), ebdriver.EventarcTriggerWrite{
		Ref: rt.ref(), Verb: "update", Rule: *rule, ValidateOnly: isTrue(r, "validateOnly"),
	})
	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	writeTriggerOp(w, r, rt, rule)
}

// patched returns the rule that results from applying the masked fields of body
// to the current trigger, validating the ones Eventarc validates.
func (h *Handler) patched(
	ctx context.Context, existing *ebdriver.Rule, cur, body *triggerJSON, mask []string,
) (*ebdriver.Rule, error) {
	next, err := applyTriggerMask(cur, body, mask)
	if err != nil {
		return nil, err
	}

	// Only the fields the patch changes are checked, so a trigger stored before
	// a rule existed can still be patched elsewhere.
	if msg := validatePatched(next, mask); msg != "" {
		return nil, cerrors.New(cerrors.InvalidArgument, msg)
	}

	if len(next.EventFilters) > maxEventFilters || len(next.Labels) > maxLabels {
		return nil, cerrors.New(cerrors.InvalidArgument, "too many eventFilters or labels")
	}

	target, ok := destinationTarget(next.Destination)
	if !ok {
		return nil, cerrors.New(cerrors.InvalidArgument, "destination is required")
	}

	if touches(mask, "destination") {
		if err := h.validateDestination(ctx, next.Destination); err != nil {
			return nil, err
		}
	}

	meta := decodeTriggerMeta(existing.Description)
	meta.ServiceAccount, meta.Labels = next.ServiceAccount, next.Labels
	meta.EventDataContentType, meta.RetryPolicy = next.EventDataContentType, next.RetryPolicy
	meta.Revision++
	meta.UpdateTime = h.clock.Now().UTC().Format(time.RFC3339Nano)

	rule := *existing
	rule.EventPattern = encodeEventPattern(next.EventFilters)
	rule.Description = encodeTriggerMeta(&meta)
	rule.Targets = []ebdriver.Target{target}

	return &rule, nil
}

// ensureBus creates the backing event bus if it does not already exist,
// recording the project as its scope.
func (h *Handler) ensureBus(ctx context.Context, project, bus string) error {
	if _, err := h.bus.GetEventBus(ctx, bus); err == nil {
		return nil
	}

	_, err := h.bus.CreateEventBus(ctx, ebdriver.EventBusConfig{Name: bus, Scope: scope.Scope{Project: project}})
	if err != nil && !cerrors.IsAlreadyExists(err) {
		return err
	}

	return nil
}

// writeCErr is gcprest.WriteCErr with a failed precondition, which Eventarc
// raises only for a stale etag, reported as the 409 ABORTED of AIP-154.
func writeCErr(w http.ResponseWriter, err error) {
	if cerrors.IsFailedPrecondition(err) {
		gcprest.WriteError(w, http.StatusConflict, "aborted", cerrors.Message(err))
		return
	}

	gcprest.WriteCErr(w, err)
}
