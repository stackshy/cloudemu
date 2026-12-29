package eventarc

import (
	"context"
	"net/http"
	"strconv"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/lifecycle"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcpiam"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// busFor is the backing event bus of a project's location.
func (h *Handler) busFor(ctx context.Context, project, location string) string {
	name, legacy := ebdriver.EventarcBusNames(project, location)
	if info, err := h.bus.GetEventBus(ctx, legacy); err == nil && info.Scope.Project == project {
		return legacy
	}

	return name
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
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "triggerId is required"))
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

	if h.rules == nil {
		gcprest.WriteCErr(w, errNoTriggers())
		return
	}

	spec := body.spec()
	if err := h.rules.NewEventarcTrigger(ctx, rt.ref(), spec); err != nil {
		writeCErr(w, err)
		return
	}

	if err := h.validateDestination(ctx, spec.Destination); err != nil {
		writeCErr(w, err)
		return
	}

	target, err := destinationTarget(spec.Destination)
	if err != nil {
		writeCErr(w, err)
		return
	}

	meta, err := h.newMeta(ctx, rt, spec)
	if err != nil {
		writeCErr(w, err)
		return
	}

	rule := &ebdriver.Rule{
		Name:         rt.id,
		EventBus:     h.busFor(ctx, rt.project, rt.location),
		EventPattern: encodeEventPattern(spec.EventFilters),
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
func (h *Handler) newMeta(ctx context.Context, rt *route, t *ebdriver.EventarcTriggerSpec) (triggerMeta, error) {
	meta := triggerMeta{
		ServiceAccount:       t.ServiceAccount,
		Labels:               t.Labels,
		UID:                  idgen.UUID(),
		Channel:              t.Channel,
		EventDataContentType: t.EventDataContentType,
		RetryPolicy:          t.RetryPolicy,
		UpdateTime:           h.clock.Now().UTC().Format(time.RFC3339Nano),
	}

	base := "projects/" + rt.project
	meta.Subscription = base + "/subscriptions/" + ebdriver.EventarcTransportName(rt.location+"-"+rt.id+"-sub", meta.UID)

	if t.Topic == "" {
		meta.Topic = base + "/topics/" + ebdriver.EventarcTransportName(rt.location+"-"+rt.id, meta.UID)
		meta.OwnsTopic = true

		return meta, nil
	}

	meta.Topic = t.Topic
	if h.transport != nil && !h.transport.TopicExists(ctx, meta.Topic) {
		return meta, cerrors.Newf(cerrors.NotFound, "Resource '%s' was not found", meta.Topic)
	}

	return meta, nil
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

	page, perr := pagination.KeyedPage(rules,
		func(v ebdriver.Rule) []string { return []string{v.Name} }, pagination.Ascending,
		r.URL.Query().Get("pageToken"), pageSize(r, maxTriggerPageSize))
	if perr != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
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
		gcprest.WriteRecorded(w, r, gcprest.AnyOrNil(triggerJSON{Name: name}, triggerTypeURL), operationMetadata)

		return
	}

	if err != nil {
		gcprest.WriteCErr(w, err)
		return
	}

	if etag := r.URL.Query().Get("etag"); etag != "" && etag != toTriggerJSON(rt.project, rt.location, existing).Etag {
		writeCErr(w, cerrors.Newf(cerrors.Aborted, "etag mismatch for '%s'", name))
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
		writeCErr(w, cerrors.Newf(cerrors.Aborted, "etag mismatch for '%s'", name))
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
// to the current trigger.
func (h *Handler) patched(
	ctx context.Context, existing *ebdriver.Rule, cur, body *triggerJSON, mask []string,
) (*ebdriver.Rule, error) {
	if h.rules == nil {
		return nil, errNoTriggers()
	}

	next, err := h.rules.PatchEventarcTrigger(ctx, cur.spec(), body.spec(), mask)
	if err != nil {
		return nil, err
	}

	if ebdriver.EventarcMaskTouches(mask, "destination") {
		if err := h.validateDestination(ctx, next.Destination); err != nil {
			return nil, err
		}
	}

	target, err := destinationTarget(next.Destination)
	if err != nil {
		return nil, err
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

// writeCErr maps a canonical error to a GCP error response.
func writeCErr(w http.ResponseWriter, err error) {
	gcprest.WriteCErr(w, err)
}
