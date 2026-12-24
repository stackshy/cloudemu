package servicebus

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

func (h *Handler) serveQueue(w http.ResponseWriter, r *http.Request, sp sbPath) {
	name := ""
	if len(sp.segs) >= namePairLen {
		name = sp.segs[1]
	}

	if name == "" {
		h.listQueues(w, r, sp)
		return
	}

	// A queue-scoped authorizationRules subtree has its own handlers. Any
	// other path beyond "queues/{name}" is rejected explicitly: falling through
	// to the queue's CRUD below would treat it as an operation on the queue
	// itself (a PUT would reset the queue's properties, a DELETE would remove
	// the queue).
	if len(sp.segs) > namePairLen {
		if eq(sp.segs[2], segAuthRules) {
			h.authRuleDispatch(w, r, sp.segs[3:], func() (authTarget, bool) {
				return h.queueAuthTargetLocked(sp, name)
			})

			return
		}

		notImplemented(w)

		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createQueue(w, r, sp, name)
	case http.MethodGet:
		h.getQueue(w, sp, name)
	case http.MethodDelete:
		h.deleteQueue(w, sp, name)
	default:
		azurearm.WriteError(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func (h *Handler) createQueue(w http.ResponseWriter, r *http.Request, sp sbPath, name string) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	var req createQueueRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		azurearm.WriteError(w, http.StatusBadRequest, "InvalidRequestContent", err.Error())
		return
	}

	h.mu.Lock()

	ns, ok := h.getNS(sp)
	if !ok {
		h.mu.Unlock()
		writeNSNotFound(w, sp.namespace)

		return
	}

	rec, existed := ns.Queues[name]

	if err := cmp.Or(checkQueueTier(ns, &req.Properties), checkQueueLimits(&req.Properties, rec)); err != nil {
		h.mu.Unlock()
		writeRequestError(w, err)

		return
	}

	now := time.Now().UTC()
	cfg := queueStoreConfig(sp.namespace+"/"+name, &req.Properties)
	maxDelivery := effectiveMaxDeliveryCount(&req.Properties)

	var err error

	if !existed {
		rec = &queueRecord{Name: name, AuthRules: map[string]*authRuleRecord{}, CreatedAt: now}
		rec.DriverURL, rec.DLQURL, err = h.ensureEntityStores(r.Context(), cfg, maxDelivery)
	} else {
		err = h.updateEntityStores(r.Context(), rec.DriverURL, rec.DLQURL, cfg, maxDelivery)
	}

	if err != nil {
		h.mu.Unlock()
		azurearm.WriteCErr(w, err)

		return
	}

	ns.Queues[name] = rec
	rec.Props = buildQueueProps(&req.Properties, rec.CreatedAt, now)
	rec.UpdatedAt = now

	resource := h.toQueueResource(sp, rec)
	h.mu.Unlock()

	azurearm.WriteJSON(w, http.StatusOK, resource)
}

func (h *Handler) getQueue(w http.ResponseWriter, sp sbPath, name string) {
	h.mu.RLock()

	ns, ok := h.getNS(sp)
	if !ok {
		h.mu.RUnlock()
		writeNSNotFound(w, sp.namespace)

		return
	}

	rec, ok := ns.Queues[name]
	if !ok {
		h.mu.RUnlock()
		azurearm.WriteError(w, http.StatusNotFound, "ResourceNotFound", "queue not found: "+name)

		return
	}

	resource := h.toQueueResource(sp, rec)
	h.mu.RUnlock()

	azurearm.WriteJSON(w, http.StatusOK, resource)
}

func (h *Handler) listQueues(w http.ResponseWriter, r *http.Request, sp sbPath) {
	h.listChildren(w, r, sp, func(ns *namespaceState) []any {
		out := make([]any, 0, len(ns.Queues))
		for _, n := range sortedKeys(ns.Queues) {
			out = append(out, h.toQueueResource(sp, ns.Queues[n]))
		}

		return out
	})
}

func (h *Handler) deleteQueue(w http.ResponseWriter, sp sbPath, name string) {
	h.mu.Lock()

	ns, ok := h.getNS(sp)
	if !ok {
		h.mu.Unlock()
		writeNSNotFound(w, sp.namespace)

		return
	}

	rec, ok := ns.Queues[name]
	if !ok {
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

		return
	}

	url := rec.DriverURL
	dlqURL := rec.DLQURL

	delete(ns.Queues, name)
	h.mu.Unlock()

	if url != "" {
		_ = h.mq.DeleteQueue(context.Background(), url)
	}

	h.deleteBackingQueue(dlqURL)

	w.WriteHeader(http.StatusOK)
}

// queueStoreConfig is the backing-store configuration of a queue.
func queueStoreConfig(name string, p *queueProperties) *mqdriver.QueueConfig {
	return &mqdriver.QueueConfig{
		Name:                       name,
		VisibilityTimeout:          lockDurationSeconds(p.LockDuration),
		DeadLetterOnExpiration:     p.DeadLetteringOnExpiration,
		RequiresDuplicateDetection: p.RequiresDuplicateDetection,
		DuplicateDetectionWindow:   dupDetectionWindow(p.DuplicateDetectionHistoryTimeWindow),
		RequiresSession:            p.RequiresSession,
	}
}

// effectiveMaxDeliveryCount is the delivery-attempt ceiling after which a
// message dead-letters, defaulting to Service Bus' documented 10.
func effectiveMaxDeliveryCount(p *queueProperties) int {
	if p.MaxDeliveryCount > 0 {
		return int(p.MaxDeliveryCount)
	}

	return defaultMaxDeliveryCount
}

// buildQueueProps synthesizes the server-computed fields and defaults a real
// Service Bus queue reports when the client omits them.
func buildQueueProps(in *queueProperties, created, updated time.Time) queueProperties {
	out := *in

	if out.LockDuration == "" {
		out.LockDuration = defaultLockDuration
	}

	if out.DefaultMessageTimeToLive == "" {
		out.DefaultMessageTimeToLive = maxTimeToLive
	}

	if out.MaxDeliveryCount == 0 {
		out.MaxDeliveryCount = defaultMaxDeliveryCount
	}

	if out.MaxSizeInMegabytes == 0 {
		out.MaxSizeInMegabytes = defaultMaxSizeMB
	}

	if out.AutoDeleteOnIdle == "" {
		out.AutoDeleteOnIdle = maxTimeToLive
	}

	if out.DuplicateDetectionHistoryTimeWindow == "" {
		out.DuplicateDetectionHistoryTimeWindow = defaultDupDetectionISO
	}

	if out.EnableBatchedOperations == nil {
		out.EnableBatchedOperations = defaultBatchedOps()
	}

	out.CountDetails = &countDetails{}
	out.CreatedAt = &created
	out.UpdatedAt = &updated
	out.AccessedAt = &updated

	return out
}

// defaultBatchedOps returns a pointer to Service Bus' enableBatchedOperations
// default (true), used when a create request omits the field. A pointer keeps an
// explicit "false" from being overwritten by the default.
func defaultBatchedOps() *bool {
	v := true

	return &v
}

func (h *Handler) toQueueResource(sp sbPath, rec *queueRecord) queueResource {
	props := rec.Props

	props.MessageCount, props.CountDetails = h.entityCounts(rec.DriverURL, rec.DLQURL)

	return queueResource{
		ID: azurearm.BuildResourceID(sp.sub, sp.rg, providerName, resourceType, sp.namespace) +
			"/queues/" + rec.Name,
		Name:       rec.Name,
		Type:       providerName + "/Namespaces/Queues",
		Properties: props,
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	return keys
}
