package eventgrid

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/recursionguard"
	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	ebdriver "github.com/stackshy/cloudemu/v2/services/eventbus/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// publishPath is the data-plane publish path a topic endpoint exposes:
// https://{topic}.{region}-1.eventgrid.azure.net/api/events.
const publishPath = "/api/events"

// maxPublishBytes is the largest publish batch Event Grid accepts (1 MB).
const maxPublishBytes = 1 << 20

// PublishHandler serves the Event Grid data-plane publish endpoint. The topic
// is taken from the request Host's leftmost label ({topic}.{region}-1.
// eventgrid.azure.net), matching how a real publisher addresses a topic.
type PublishHandler struct {
	bus ebdriver.EventBus
	// keys returns the shared access keys publishers sign with. It is nil when
	// bus keeps none; publish requests are then not authenticated.
	keys ebdriver.EventGridTopicKeys
}

// NewPublishHandler returns the Event Grid data-plane publish handler backed by b.
func NewPublishHandler(b ebdriver.EventBus) *PublishHandler {
	p := &PublishHandler{bus: b}

	if k, ok := b.(ebdriver.EventGridTopicKeys); ok {
		p.keys = k
	}

	return p
}

// AuthScheme is how the callers of an Event Grid endpoint sign in.
const AuthScheme server.AuthScheme = "azure-event-grid"

// AccessKeys returns the shared access keys publishers to topic sign with.
// checked is false when the bus keeps no keys or has no such topic.
func (p *PublishHandler) AccessKeys(ctx context.Context, topic string) (keys []string, checked bool, err error) {
	if p.keys == nil || topic == "" {
		return nil, false, nil
	}

	_, err = p.bus.GetEventBus(ctx, topic)
	if cerrors.IsNotFound(err) {
		return nil, false, nil
	}

	if err != nil {
		return nil, true, err
	}

	k, err := p.keys.TopicKeys(ctx, topic)
	if err != nil {
		return nil, true, err
	}

	return []string{k.Key1, k.Key2}, true, nil
}

// LocalAuthDisabled reports whether topic takes Entra tokens only.
func (p *PublishHandler) LocalAuthDisabled(ctx context.Context, topic string) bool {
	info, err := p.bus.GetEventBus(ctx, topic)

	return err == nil && info.DisableLocalAuth
}

// claims accepts POST requests to the /api/events publish path.
func (*PublishHandler) claims(r *http.Request) bool {
	return r.Method == http.MethodPost && r.URL.Path == publishPath
}

// Routes declares the event publish path.
func (p *PublishHandler) Routes() []server.Route {
	return server.WithCodec(azurearm.DataPlane(azurearm.DataPlaneErrors()), []server.Route{{
		Service: providerName, DataPlane: scope.DataPlaneEventGrid, Auth: AuthScheme,
		Match: server.Match{Template: publishPath, Methods: []string{http.MethodPost}}, Owns: p.claims,
	}})
}

// HostSuffixes returns the DNS suffixes of the topic and namespace endpoints in
// every cloud, each with its leading dot.
func HostSuffixes() []string {
	return []string{".eventgrid.azure.net", ".eventgrid.azure.cn", ".eventgrid.azure.us"}
}

// hostResource returns the topic or namespace the request's host names, or ""
// when the host is not an Event Grid endpoint.
func hostResource(r *http.Request) string {
	req, _ := scope.FromContext(r.Context())

	return req.DataPlane.Key
}

// ServeHTTP decodes the batch in the topic's input
// schema and publishes it to the topic named by the request Host.
func (p *PublishHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	topic := hostResource(r)
	if topic == "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonInvalidRequest,
			"publish host must be {topic}.{region}-1.eventgrid.azure.net"))

		return
	}

	ctx := withDeliveryDepth(r)

	info, err := p.bus.GetEventBus(ctx, topic)
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.NotFound, azurearm.ReasonNotFound, "The topic "+topic+" was not found."))
		return
	}

	if strings.EqualFold(info.PublicNetworkAccess, "Disabled") {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.PermissionDenied, azurearm.ReasonForbidden, "Publishing to "+topic+
			" is rejected because public network access is disabled for the topic."))

		return
	}

	body, ok := readPublishBody(w, r)
	if !ok {
		return
	}

	events, msg := decodePublishedEvents(info.InputSchema, body, topic)
	if msg != "" {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, msg))
		return
	}

	if _, err := p.bus.PutEvents(ctx, events); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// readPublishBody reads at most maxPublishBytes. A larger batch is answered 413,
// as Event Grid does for a batch over 1 MB.
func readPublishBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPublishBytes+1))
	if err != nil {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonBadRequest, "could not read the request body"))
		return nil, false
	}

	if len(body) > maxPublishBytes {
		azurearm.WriteCErr(w, cerrors.NewReason(cerrors.InvalidArgument, azurearm.ReasonRequestEntityTooLarge,
			"The maximum size ("+strconv.Itoa(maxPublishBytes)+") has been exceeded."))

		return nil, false
	}

	return body, true
}

// withDeliveryDepth seeds the request context with the re-entrant delivery
// depth carried on recursionguard.DepthHeader. A WebHook subscription whose
// endpointUrl points back here re-enters this handler over HTTP, where the
// in-process depth can't ride the goroutine; reading it off the header keeps a
// self-referential publish->deliver->publish chain counting toward the cap.
func withDeliveryDepth(r *http.Request) context.Context {
	ctx := r.Context()
	if d, err := strconv.Atoi(r.Header.Get(recursionguard.DepthHeader)); err == nil && d > 0 {
		ctx = recursionguard.WithDepth(ctx, d)
	}

	return ctx
}

func parseEventTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}

	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}

	return time.Time{}
}
