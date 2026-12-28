// Package queue implements the Azure Queue Storage REST+XML wire protocol as a
// server.Handler. Real azure-sdk-for-go azqueue clients configured with a
// custom service URL hit this handler the same way they hit
// {account}.queue.core.windows.net.
//
// It maps the Azure Queue REST surface onto the shared messagequeue driver:
//
//	PUT    /{queue}                              : create queue
//	DELETE /{queue}                              : delete queue
//	GET    /?comp=list                           : list queues
//	POST   /{queue}/messages                     : enqueue message
//	GET    /{queue}/messages                     : dequeue messages
//	DELETE /{queue}/messages/{messageid}?popreceipt=… : delete message
//
// Message bodies are XML <QueueMessage><MessageText>… envelopes; the SDK
// base64-encodes application payloads into MessageText, so this handler treats
// MessageText as an opaque string and round-trips it verbatim.
//
// Less-used surfaces (metadata, ACLs, message update/peek/clear, service
// properties) are not yet wired and return 501.
package queue

import (
	"encoding/xml"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	"github.com/stackshy/cloudemu/v2/server/wire/azurestorage"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
	storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"
)

const (
	contentTypeXML = "application/xml"

	// xmsVersion is the Queue Storage service version we report.
	xmsVersion = "2018-03-28"

	compList     = "list"
	compMetadata = "metadata"

	// segMessages is the path segment of the queue message surface.
	segMessages = "messages"

	// maxUpdateVisibilityTimeout is the Azure ceiling for a message's visibility
	// timeout (7 days, in seconds).
	maxUpdateVisibilityTimeout = 7 * 24 * 60 * 60

	// minNumOfMessages / maxNumOfMessages bound the numofmessages query parameter
	// for Get Messages and Peek Messages. Azure rejects anything outside [1, 32].
	minNumOfMessages = 1
	maxNumOfMessages = 32

	// maxEnqueueBodyBytes caps a single enqueued message body. Azure allows up
	// to 64 KiB; we use a generous 1 MiB cap.
	maxEnqueueBodyBytes = 1 << 20

	// defaultMessageTTLSeconds is the message time-to-live Put Message applies
	// when the messagettl query parameter is omitted.
	defaultMessageTTLSeconds = 7 * 24 * 60 * 60

	// neverExpireTTL is the messagettl value meaning "the message never expires".
	neverExpireTTL = -1
)

// neverExpires is the ExpirationTime Azure reports for a message that never
// expires: the maximal DateTime, 9999-12-31T23:59:59Z.
func neverExpires() time.Time { return time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC) }

// Handler serves Azure Queue Storage REST requests against a messagequeue
// driver.
type Handler struct {
	mq       mqdriver.MessageQueue
	accounts storagedriver.AzureStorageAccounts
}

// New returns a Queue handler backed by mq.
func New(mq mqdriver.MessageQueue) *Handler {
	return &Handler{mq: mq}
}

// claims returns true for requests that look like Azure Queue Storage calls.
// These are non-ARM data-plane URLs; the detection signals are disjoint from
// the Blob fallback:
//
//   - /{queue}/messages and /{queue}/messages/{id}: the "/messages" segment
//     is the queue data-plane marker. NOTE: this is not strictly disjoint from
//     Blob: a blob literally named "messages" (or under a "messages/" prefix)
//     has the same shape. Azure separates them only by the {account}.queue vs
//     {account}.blob hostname, invisible behind a shared endpoint. When both
//     handlers are wired, the Queue handler owns this shape; a blob named
//     "messages" is a known collision.
//   - PUT|DELETE /{queue} with no restype=container query: Blob container ops
//     always carry restype=container, so a bare PUT/DELETE on a single path
//     segment is a queue create/delete. Disjoint from Blob container ops.
//   - GET /?comp=list (list queues) and the account-level service calls
//     (?restype=service|account): these shapes are byte-for-byte identical to
//     Blob's, and Azure tells them apart by hostname. The Queue handler claims
//     them on an {account}.queue host, and on a bare host only for a Queue
//     client (see IsClient). Every other root request goes to Blob.
//
// A path-style /{account}/ prefix naming an existing storage account is
// peeled before the shape checks (see resolve).
//
// Registered before the permissive Blob fallback so these shapes win.
func (h *Handler) claims(r *http.Request) bool {
	if strings.HasPrefix(r.URL.Path, "/subscriptions/") {
		return false
	}

	// A storage host names its service, so a request to another service's
	// host (such as {account}.blob.core.windows.net) is never a Queue call.
	_, svc, storageHost := azurearm.StorageHost(r.Host)
	if storageHost && svc != azurearm.StorageServiceQueue {
		return false
	}

	_, path := h.Address(r)
	queue, sub, _ := parseQueuePath(path)
	q := r.URL.Query()

	switch {
	case sub == segMessages:
		// /{queue}/messages[/{id}]: the unambiguous queue message surface.
		return true
	case queue == "":
		return matchesRootOp(r, storageHost)
	case sub != "" || q.Get("restype") != "" || r.Header.Get("X-Ms-Blob-Type") != "":
		// Blob container ops carry restype=container and Put Blob carries
		// x-ms-blob-type.
		return false
	}

	return matchesQueueOp(r.Method, q.Get("comp"))
}

// Routes declares Queue Storage on a queue host, which names the service, and
// as a member of the bare-host storage group: there the account a path names
// shows only in stored state.
func (h *Handler) Routes() []server.Route {
	return server.WithCodec(azurestorage.Storage(errorTable()), []server.Route{
		{
			Service: storageService, DataPlane: scope.DataPlaneStorage, Auth: AuthScheme,
			Match: server.Match{Hosts: azurearm.StorageHostPatterns(azurearm.StorageServiceQueue)},
			Owns:  azurearm.OutsideSubscriptions,
		},
		{Service: storageService, DataPlane: scope.DataPlaneStorage, Auth: AuthScheme,
			Catchall: true, Group: azurearm.StorageBareHostGroup, Owns: azurearm.OffStorageHost, Probe: h.claims},
	})
}

// AuthScheme is how the callers of the queue service sign in.
const AuthScheme server.AuthScheme = "azure-queue"

// storageService is the resource provider namespace of the service.
const storageService = "Microsoft.Storage"

// matchesRootOp reports whether an account-root request is a Queue call: List
// Queues or an account-level service call, on a queue host or from a Queue
// client.
func matchesRootOp(r *http.Request, queueHost bool) bool {
	q := r.URL.Query()
	listQueues := r.Method == http.MethodGet && q.Get("comp") == compList && q.Get("restype") == ""

	return (listQueues || azurearm.IsStorageServiceOp(q)) && (queueHost || IsClient(r))
}

// matchesQueueOp reports whether a bare /{queue} request is a queue create,
// delete or metadata call.
func matchesQueueOp(method, comp string) bool {
	switch method {
	case http.MethodPut:
		return comp == "" || comp == compMetadata
	case http.MethodDelete:
		return comp == ""
	case http.MethodGet, http.MethodHead:
		// GET|HEAD /{queue}?comp=metadata: queue properties.
		return comp == compMetadata
	}

	return false
}

// ServeHTTP routes on the parsed path shape.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Ms-Version", xmsVersion)
	azurearm.SetStorageRequestIDs(w, r)

	account, path := h.Address(r)
	queue, sub, msgID := parseQueuePath(path)
	q := r.URL.Query()

	if queue != "" {
		queue = queueKey(account, queue)
	}

	switch {
	case queue == "" && r.Method == http.MethodGet && q.Get("comp") == compList:
		h.listQueues(w, r, account)
	case queue == "" && azurearm.IsStorageServiceOp(q):
		azurearm.ServeStorageServiceOp(w, r)
	case queue == "":
		writeErr(w, cerrors.New(cerrors.Unimplemented, "operation not supported on root"))
	case sub == segMessages && msgID == "":
		h.messagesOp(w, r, queue)
	case sub == segMessages:
		h.messageIDOp(w, r, queue, msgID)
	case sub == "":
		h.queueOp(w, r, queue)
	default:
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidURI, "unrecognized queue path"))
	}
}

// parseQueuePath splits "/queue/messages/id" into ("queue", "messages", "id").
// For "/queue" it returns ("queue", "", ""); for "/queue/messages" it returns
// ("queue", "messages", "").
func parseQueuePath(path string) (queue, sub, msgID string) {
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		return "", "", ""
	}

	const maxParts = 3
	parts := strings.SplitN(path, "/", maxParts)
	queue = parts[0]

	if len(parts) > 1 {
		sub = parts[1]
	}

	if len(parts) > 2 {
		msgID = parts[2]
	}

	return queue, sub, msgID
}

func (h *Handler) queueOp(w http.ResponseWriter, r *http.Request, queue string) {
	if r.URL.Query().Get("comp") == compMetadata {
		h.metadataOp(w, r, queue)
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.createQueue(w, r, queue)
	case http.MethodDelete:
		h.deleteQueue(w, r, queue)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// metadataOp handles GET|PUT /{queue}?comp=metadata (queue properties + metadata).
func (h *Handler) metadataOp(w http.ResponseWriter, r *http.Request, queue string) {
	svc, ok := h.mq.(mqdriver.AzureQueueStorage)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "queue metadata is not supported by this queue driver"))
		return
	}

	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		getQueueMetadata(w, r, svc, url)
	case http.MethodPut:
		setQueueMetadata(w, r, svc, url)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func getQueueMetadata(w http.ResponseWriter, r *http.Request, svc mqdriver.AzureQueueStorage, url string) {
	meta, err := svc.GetQueueMetadata(r.Context(), url)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("x-ms-approximate-messages-count", strconv.Itoa(meta.ApproximateMessageCount))

	azurearm.WriteStorageMetadata(w, meta.Metadata)

	w.WriteHeader(http.StatusOK)
}

func setQueueMetadata(w http.ResponseWriter, r *http.Request, svc mqdriver.AzureQueueStorage, url string) {
	if err := svc.SetQueueMetadata(r.Context(), url, metadataFromHeaders(r.Header)); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) createQueue(w http.ResponseWriter, r *http.Request, queue string) {
	if _, name := storagedriver.SplitAzureContainerKey(queue); !storagedriver.ValidAzureQueueName(name) {
		if !storagedriver.AzureStorageNameLengthOK(name) {
			writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonOutOfRangeInput,
				"The specified resource name length is not within the permissible limits."))
			return
		}

		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidResourceName,
			"The specified resource name contains invalid characters."))

		return
	}

	metadata := metadataFromHeaders(r.Header)

	_, err := h.mq.CreateQueue(r.Context(), mqdriver.QueueConfig{Name: queue, Metadata: metadata})
	if err != nil {
		if cerrors.IsAlreadyExists(err) {
			h.handleDuplicateCreate(w, r, queue, metadata)
			return
		}

		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusCreated)
}

// handleDuplicateCreate resolves the idempotency of a Create Queue on a name that
// already exists: Azure returns 204 No Content when the requested metadata matches
// the existing queue's, and 409 QueueAlreadyExists when it differs.
func (h *Handler) handleDuplicateCreate(w http.ResponseWriter, r *http.Request, queue string, requested map[string]string) {
	svc, ok := h.mq.(mqdriver.AzureQueueStorage)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	meta, err := svc.GetQueueMetadata(r.Context(), url)
	if err != nil {
		writeErr(w, err)
		return
	}

	if maps.Equal(requested, meta.Metadata) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	writeErr(w, cerrors.New(cerrors.AlreadyExists, "The specified queue already exists."))
}

func (h *Handler) deleteQueue(w http.ResponseWriter, r *http.Request, queue string) {
	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.mq.DeleteQueue(r.Context(), url); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// IsPeek reports whether a read of messages with the query q only looks at
// them. The authenticate stage asks here too, so a token that may only read
// never dequeues. The REST reference names no other spelling than true; the
// case is ignored.
func IsPeek(q url.Values) bool { return strings.EqualFold(q.Get("peekonly"), "true") }

// messagesOp handles POST (enqueue) and GET (dequeue) on /{queue}/messages.
func (h *Handler) messagesOp(w http.ResponseWriter, r *http.Request, queue string) {
	switch r.Method {
	case http.MethodPost:
		h.enqueue(w, r, queue)
	case http.MethodGet:
		if IsPeek(r.URL.Query()) {
			h.peek(w, r, queue)
			return
		}

		h.dequeue(w, r, queue)
	case http.MethodDelete:
		// DELETE /{queue}/messages with no id = clear queue.
		h.clearQueue(w, r, queue)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, "method not allowed"))
	}
}

func (h *Handler) enqueue(w http.ResponseWriter, r *http.Request, queue string) {
	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEnqueueBodyBytes))
	if err != nil {
		writeErr(w, cerrors.New(cerrors.InvalidArgument, "could not read body"))
		return
	}

	var req enqueueRequest
	if err := xml.Unmarshal(body, &req); err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidXMLDocument, "malformed request body"))
		return
	}

	visTimeout := atoiDefault(r.URL.Query().Get("visibilitytimeout"), 0)

	ttlSeconds, ok := parseMessageTTL(w, r.URL.Query().Get("messagettl"))
	if !ok {
		return
	}

	out, err := h.mq.SendMessage(r.Context(), mqdriver.SendMessageInput{
		QueueURL:          url,
		Body:              req.MessageText,
		DelaySeconds:      visTimeout,
		MessageTTLSeconds: &ttlSeconds,
	})
	if err != nil {
		writeErr(w, err)
		return
	}

	resp := messagesList{Messages: []messageXML{{
		MessageID:       out.MessageID,
		InsertionTime:   out.InsertedAt.UTC().Format(http.TimeFormat),
		ExpirationTime:  displayExpiry(out.ExpiresAt).UTC().Format(http.TimeFormat),
		PopReceipt:      encodePopReceipt(out.PopReceipt),
		TimeNextVisible: out.VisibleAt.UTC().Format(http.TimeFormat),
	}}}

	writeXML(w, http.StatusCreated, resp)
}

func (h *Handler) dequeue(w http.ResponseWriter, r *http.Request, queue string) {
	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	q := r.URL.Query()

	maxMsgs, ok := parseNumOfMessages(w, q.Get("numofmessages"))
	if !ok {
		return
	}

	visTimeout := atoiDefault(q.Get("visibilitytimeout"), 0)

	msgs, err := h.dequeueMessages(r, url, maxMsgs, visTimeout)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := messagesList{}

	for i := range msgs {
		m := &msgs[i]
		out.Messages = append(out.Messages, messageXML{
			MessageID:       m.MessageID,
			InsertionTime:   m.InsertedAt.UTC().Format(http.TimeFormat),
			ExpirationTime:  displayExpiry(m.ExpiresAt).UTC().Format(http.TimeFormat),
			PopReceipt:      encodePopReceipt(m.ReceiptHandle),
			TimeNextVisible: m.LockedUntil.UTC().Format(http.TimeFormat),
			DequeueCount:    int64(m.ReceiveCount),
			MessageText:     m.Body,
		})
	}

	writeXML(w, http.StatusOK, out)
}

// dequeueMessages retrieves messages using the Azure Queue Storage surface when
// the driver exposes it (respecting the 32-message max), falling back to the
// cross-cloud receive path otherwise.
func (h *Handler) dequeueMessages(r *http.Request, url string, maxMsgs, visTimeout int) ([]mqdriver.Message, error) {
	if svc, ok := h.mq.(mqdriver.AzureQueueStorage); ok {
		return svc.DequeueMessages(r.Context(), url, maxMsgs, visTimeout)
	}

	return h.mq.ReceiveMessages(r.Context(), mqdriver.ReceiveMessageInput{
		QueueURL:          url,
		MaxMessages:       maxMsgs,
		VisibilityTimeout: visTimeout,
	})
}

// peek handles GET /{queue}/messages?peekonly=true: a non-destructive read
// that leaves message visibility unchanged and issues no pop receipts.
func (h *Handler) peek(w http.ResponseWriter, r *http.Request, queue string) {
	svc, ok := h.mq.(mqdriver.AzureQueueStorage)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "peek is not supported by this queue driver"))
		return
	}

	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	maxMsgs, ok := parseNumOfMessages(w, r.URL.Query().Get("numofmessages"))
	if !ok {
		return
	}

	msgs, err := svc.PeekMessages(r.Context(), url, maxMsgs)
	if err != nil {
		writeErr(w, err)
		return
	}

	out := peekMessagesList{}
	for _, m := range msgs {
		out.Messages = append(out.Messages, peekMessageXML{
			MessageID:      m.MessageID,
			InsertionTime:  m.InsertedAt.UTC().Format(http.TimeFormat),
			ExpirationTime: displayExpiry(m.ExpiresAt).UTC().Format(http.TimeFormat),
			DequeueCount:   int64(m.ReceiveCount),
			MessageText:    m.Body,
		})
	}

	writeXML(w, http.StatusOK, out)
}

func (h *Handler) clearQueue(w http.ResponseWriter, r *http.Request, queue string) {
	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	if err := h.mq.PurgeQueue(r.Context(), url); err != nil {
		writeErr(w, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// messageIDOp handles DELETE and PUT on /{queue}/messages/{messageid}.
func (h *Handler) messageIDOp(w http.ResponseWriter, r *http.Request, queue, msgID string) {
	switch r.Method {
	case http.MethodDelete:
		h.deleteMessage(w, r, queue)
	case http.MethodPut:
		h.updateMessage(w, r, queue, msgID)
	default:
		writeErr(w, cerrors.NewReason(cerrors.Unimplemented, azurestorage.ReasonMethodNotAllowed, "method not allowed"))
	}
}

// deleteMessage handles DELETE /{queue}/messages/{messageid}?popreceipt=….
func (h *Handler) deleteMessage(w http.ResponseWriter, r *http.Request, queue string) {
	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	popReceipt := r.URL.Query().Get("popreceipt")
	if popReceipt == "" {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidQueryParameterValue, "popreceipt is required"))
		return
	}

	if err := h.mq.DeleteMessage(r.Context(), url, decodePopReceipt(popReceipt)); err != nil {
		// The queue was already resolved, so a NotFound here means the message or
		// its pop receipt did not match: Azure returns 404 MessageNotFound.
		if cerrors.IsNotFound(err) {
			writeErr(w, wire.WithReason(err, azurestorage.ReasonMessageNotFound))
			return
		}

		writeErr(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// updateMessage handles PUT /{queue}/messages/{id}?popreceipt=…&visibilitytimeout=….
// It renews visibility and optionally replaces the message body, returning a new
// pop receipt in x-ms-popreceipt (Azure Update Message).
func (h *Handler) updateMessage(w http.ResponseWriter, r *http.Request, queue, msgID string) {
	svc, ok := h.mq.(mqdriver.AzureQueueStorage)
	if !ok {
		writeErr(w, cerrors.New(cerrors.Unimplemented, "update message is not supported by this queue driver"))
		return
	}

	url, err := h.resolveQueueURL(r, queue)
	if err != nil {
		writeErr(w, err)
		return
	}

	q := r.URL.Query()

	popReceipt := q.Get("popreceipt")
	if popReceipt == "" {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidQueryParameterValue, "popreceipt is required"))
		return
	}

	visTimeout, ok := parseVisibilityTimeout(w, q.Get("visibilitytimeout"))
	if !ok {
		return
	}

	body, err := readMessageText(w, r)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidXMLDocument, "malformed request body"))
		return
	}

	res, err := svc.UpdateMessage(r.Context(), url, msgID, decodePopReceipt(popReceipt), visTimeout, body)
	if err != nil {
		// The queue was already resolved, so a NotFound here means the message
		// or its pop receipt did not match.
		if cerrors.IsNotFound(err) {
			writeErr(w, wire.WithReason(err, azurestorage.ReasonMessageNotFound))
			return
		}

		writeErr(w, err)

		return
	}

	w.Header().Set("X-Ms-Popreceipt", encodePopReceipt(res.PopReceipt))
	w.Header().Set("x-ms-time-next-visible", res.TimeNextVisible.UTC().Format(http.TimeFormat))
	w.WriteHeader(http.StatusNoContent)
}

// resolveQueueURL maps an Azure queue name to the driver's internal queue URL
// via ListQueues. The messagequeue driver keys queues by an opaque URL rather
// than by name, so we look the name up.
func (h *Handler) resolveQueueURL(r *http.Request, queue string) (string, error) {
	queues, err := h.mq.ListQueues(r.Context(), "")
	if err != nil {
		return "", err
	}

	for _, qi := range queues {
		if qi.Name == queue {
			return qi.URL, nil
		}
	}

	return "", cerrors.Newf(cerrors.NotFound, "queue %q not found", queue)
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}

	if n, err := strconv.Atoi(s); err == nil {
		return n
	}

	return def
}

// parseVisibilityTimeout validates the required visibilitytimeout parameter for
// Update Message: a non-negative integer no larger than 7 days. It writes a 400
// and returns ok=false on a bad value.
func parseVisibilityTimeout(w http.ResponseWriter, raw string) (int, bool) {
	if raw == "" {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidQueryParameterValue, "visibilitytimeout is required"))
		return 0, false
	}

	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 || v > maxUpdateVisibilityTimeout {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonOutOfRangeQueryParameterValue,
			"visibilitytimeout is out of range"))
		return 0, false
	}

	return v, true
}

// parseMessageTTL validates the optional messagettl parameter for Put Message:
// a positive number of seconds, or -1 meaning the message never expires. An
// absent value returns Azure's documented default of 7 days. It writes a 400
// and returns ok=false on a bad value.
func parseMessageTTL(w http.ResponseWriter, raw string) (int, bool) {
	if raw == "" {
		return defaultMessageTTLSeconds, true
	}

	v, err := strconv.Atoi(raw)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidQueryParameterValue,
			"Value for one of the query parameters specified in the request URI is invalid."))

		return 0, false
	}

	if v != neverExpireTTL && v < 1 {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonOutOfRangeQueryParameterValue, "messagettl is out of range"))
		return 0, false
	}

	return v, true
}

// displayExpiry returns t, or, for a message that never expires (the zero
// time.Time internal marker), the maximal DateTime Azure reports for it,
// rather than formatting the zero time as year 0001 (which would look already
// expired).
func displayExpiry(t time.Time) time.Time {
	if t.IsZero() {
		return neverExpires()
	}

	return t
}

// parseNumOfMessages validates the optional numofmessages parameter for Get
// Messages and Peek Messages. An absent value defaults to 1; a present value
// must be an integer in [1, 32]. A non-integer is a 400 InvalidQueryParameterValue
// and an out-of-range integer is a 400 OutOfRangeQueryParameterValue carrying the
// permissible bounds, matching real Azure Queue Storage. It writes the error and
// returns ok=false on a bad value.
func parseNumOfMessages(w http.ResponseWriter, raw string) (int, bool) {
	if raw == "" {
		return minNumOfMessages, true
	}

	n, err := strconv.Atoi(raw)
	if err != nil {
		writeErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurestorage.ReasonInvalidQueryParameterValue,
			"Value for one of the query parameters specified in the request URI is invalid."))

		return 0, false
	}

	if n < minNumOfMessages || n > maxNumOfMessages {
		writeQueryParameterRangeError(w, "numofmessages", raw, minNumOfMessages, maxNumOfMessages)
		return 0, false
	}

	return n, true
}

// readMessageText reads an optional <QueueMessage><MessageText> body, returning
// nil when the body is empty (visibility-only update).
func readMessageText(w http.ResponseWriter, r *http.Request) (*string, error) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxEnqueueBodyBytes))
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(string(data)) == "" {
		return nil, nil
	}

	var req enqueueRequest
	if err := xml.Unmarshal(data, &req); err != nil {
		return nil, err
	}

	return &req.MessageText, nil
}

// metadataFromHeaders collects x-ms-meta-{name} request headers into a map.
func metadataFromHeaders(h http.Header) map[string]string {
	return azurearm.StorageMetadata(h)
}

func writeXML(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentTypeXML)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(v)
}

// writeQueryParameterRangeError emits the Azure Queue Storage 400
// OutOfRangeQueryParameterValue error, including the offending parameter's name
// and value plus the permitted [min, max] bounds, as real Queue Storage does.
func writeQueryParameterRangeError(w http.ResponseWriter, name, value string, minVal, maxVal int) {
	e := errorTable().Reasons[azurestorage.ReasonOutOfRangeQueryParameterValue]

	w.Header().Set("Content-Type", contentTypeXML)
	w.Header().Set("X-Ms-Error-Code", e.Code)
	w.WriteHeader(e.Status)
	_, _ = w.Write([]byte(xml.Header))
	_ = xml.NewEncoder(w).Encode(queryParamRangeErrorXML{
		Code:                e.Code,
		Message:             "One of the query parameters specified in the request URI is outside the permissible range.",
		QueryParameterName:  name,
		QueryParameterValue: value,
		MinimumAllowed:      strconv.Itoa(minVal),
		MaximumAllowed:      strconv.Itoa(maxVal),
	})
}
