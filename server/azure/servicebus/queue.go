package servicebus

import (
	"net/http"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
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
			h.authRuleDispatch(w, r, sp.segs[3:], &authTarget{
				scope:    mqdriver.AzureAuthorizationScope{Namespace: sp.ref(), Queue: name},
				idPrefix: nsIDPrefix(sp) + "/queues/" + name,
				nsPrefix: nsIDPrefix(sp),
				typeStr:  providerName + "/Namespaces/Queues/AuthorizationRules",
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
		q, err := h.sb.GetNamespaceQueue(r.Context(), sp.ref(), name)
		if err != nil {
			writeErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toQueueResource(sp, q))
	case http.MethodDelete:
		existed, err := h.sb.DeleteNamespaceQueue(r.Context(), sp.ref(), name)
		writeDeleted(w, existed, err)
	default:
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.Unimplemented, azurearm.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) createQueue(w http.ResponseWriter, r *http.Request, sp sbPath, name string) {
	var req createQueueRequest
	if !decodeBody(w, r, &req) {
		return
	}

	settings := mqdriver.AzureQueueSettings(req.Properties)

	q, err := h.sb.PutNamespaceQueue(r.Context(), sp.ref(), name, &settings)
	if err != nil {
		writeErr(w, err)
		return
	}

	azurearm.WriteJSON(w, http.StatusOK, toQueueResource(sp, q))
}

func (h *Handler) listQueues(w http.ResponseWriter, r *http.Request, sp sbPath) {
	list(w, r, func(q *mqdriver.AzureQueue) any { return toQueueResource(sp, q) }, func() ([]mqdriver.AzureQueue, error) {
		return h.sb.ListNamespaceQueues(r.Context(), sp.ref())
	})
}

func toQueueResource(sp sbPath, q *mqdriver.AzureQueue) queueResource {
	total, details := toCounts(q.Counts)

	return queueResource{
		ID:   nsIDPrefix(sp) + "/queues/" + q.Name,
		Name: q.Name,
		Type: providerName + "/Namespaces/Queues",
		Properties: queueProperties{
			queueSettings: queueSettings(q.Settings),
			MessageCount:  total,
			CountDetails:  details,
			CreatedAt:     q.CreatedAt,
			UpdatedAt:     q.UpdatedAt,
			AccessedAt:    q.UpdatedAt,
		},
	}
}

// toCounts renders live message counts. messageCount is the total of active,
// dead-lettered and scheduled messages, as Service Bus reports it.
func toCounts(c mqdriver.AzureMessageCounts) (total int64, details *countDetails) {
	return c.Active + c.DeadLetter + c.Scheduled, &countDetails{
		ActiveMessageCount: c.Active, DeadLetterMessageCount: c.DeadLetter, ScheduledMessageCount: c.Scheduled,
	}
}
