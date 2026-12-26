package sns

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

const (
	attrTrueValue   = "true"
	keyMessage      = "Message"
	keyMessageID    = "MessageId"
	keyTopicArn     = "TopicArn"
	keyTimestamp    = "Timestamp"
	keyType         = "Type"
	keyToken        = "Token"
	keySubscribeURL = "SubscribeURL"
	keyTopicName    = "TopicName"

	protocolHTTP  = "http"
	protocolHTTPS = "https"

	// httpDeliveryTimeout bounds one POST to a subscriber (real SNS allows 15s).
	httpDeliveryTimeout = 5 * time.Second
	// httpDeliveryAttempts and httpRetryDelay are a simplified delivery policy:
	// retryable failures (network errors, 5xx, 429) are retried a couple of
	// times with a short linear backoff instead of the real 3 retries 20s apart.
	httpDeliveryAttempts = 3
	httpRetryDelay       = 200 * time.Millisecond

	httpUserAgent   = "Amazon Simple Notification Service Agent"
	httpContentType = "text/plain; charset=UTF-8"
	timestampLayout = "2006-01-02T15:04:05.000Z"

	msgTypeNotification   = "Notification"
	msgTypeSubscribe      = "SubscriptionConfirmation"
	msgTypeUnsubscribe    = "UnsubscribeConfirmation"
	snsTopicHeader        = "x-amz-sns-topic-arn"
	snsMessageIDHeader    = "x-amz-sns-message-id"
	snsMessageTypeHeader  = "x-amz-sns-message-type"
	snsSubscriptionHeader = "x-amz-sns-subscription-arn"
	snsRawHeader          = "x-amz-sns-rawdelivery"
)

// HTTPDoer is the outbound HTTP seam http(s) subscriptions are delivered
// through. The default is a client with a short timeout that does not follow
// redirects; SetHTTPClient swaps it (tests inject an httptest-backed client).
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// SetHTTPClient wires the client http(s) subscription deliveries are sent with.
func (m *Mock) SetHTTPClient(c HTTPDoer) { m.httpClient = c }

func defaultHTTPClient() HTTPDoer {
	return &http.Client{
		Timeout:       httpDeliveryTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// httpState is the delivery machinery of a Mock.
type httpState struct {
	httpClient HTTPDoer
	disp       dispatcherRef
	signerOnce sync.Once
	signer     *messageSigner
	signerErr  error
}

func newHTTPState(o *config.Options) httpState {
	return httpState{httpClient: defaultHTTPClient(), disp: newDispatcherRef(o)}
}

func isHTTPProtocol(p string) bool { return p == protocolHTTP || p == protocolHTTPS }

// SigningCertificatePEM returns the PEM certificate http(s) deliveries are
// signed with; the wire layer serves it at SigningCertPath.
func (m *Mock) SigningCertificatePEM() ([]byte, error) {
	s, err := m.messageSigner()
	if err != nil {
		return nil, errors.Newf(errors.Internal, "%v", err)
	}

	return s.certPEM, nil
}

func (m *Mock) messageSigner() (*messageSigner, error) {
	m.signerOnce.Do(func() { m.signer, m.signerErr = newMessageSigner(m.opts.Clock.Now()) })

	return m.signer, m.signerErr
}

// baseURL is the endpoint links handed to subscribers point at: the URL the
// caller reached the emulator on for this request, else the regional SNS
// endpoint (typed-API use and cross-service publishes carry no request).
func baseURL(ctx context.Context, region string) string {
	if u, ok := endpointctx.From(ctx); ok {
		return u
	}

	return "https://sns." + region + ".amazonaws.com"
}

// httpDelivery is one message to POST to one http(s) subscription.
type httpDelivery struct {
	endpoint, msgType, msgID, topicARN, subARN, body string
	raw                                              bool
	topicName                                        string
	tries                                            int
	// slotHeld marks a delivery handed a freed endpoint slot directly by
	// release, so it skips acquire and can't be overtaken by a newer delivery.
	slotHeld bool
}

// post makes one attempt. retry reports whether a failure is retryable (network
// error, 5xx or 429); every other non-2xx status is a permanent failure.
func (m *Mock) post(ctx context.Context, d *httpDelivery) (retry, ok bool) {
	// The subscriber may take its time, and the call changes no state.
	unpark := snapshot.Park(ctx)
	defer unpark()

	ctx, cancel := context.WithTimeout(ctx, httpDeliveryTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewReader([]byte(d.body)))
	if err != nil {
		return false, false
	}

	// SNS sends these header names in lower case, so they are set verbatim.
	req.Header["Content-Type"] = []string{httpContentType}
	req.Header["User-Agent"] = []string{httpUserAgent}
	req.Header[snsMessageTypeHeader] = []string{d.msgType}
	req.Header[snsMessageIDHeader] = []string{d.msgID}
	req.Header[snsTopicHeader] = []string{d.topicARN}

	if d.subARN != "" {
		req.Header[snsSubscriptionHeader] = []string{d.subARN}
	}

	if d.raw {
		req.Header[snsRawHeader] = []string{attrTrueValue}
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return ctx.Err() == nil, false
	}

	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20)) //nolint:mnd // bounded drain

	switch {
	case resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices:
		return false, true
	case resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests:
		return true, false
	default:
		return false, false
	}
}

// signedJSON signs fields (in string-to-sign order) and renders body, the full
// message including the signature fields, as JSON.
func (m *Mock) signedJSON(body map[string]any, fields []field, version, base string) (string, error) {
	s, err := m.messageSigner()
	if err != nil {
		return "", err
	}

	sig, err := s.sign(stringToSign(fields), version)
	if err != nil {
		return "", err
	}

	body["SignatureVersion"] = version
	body["Signature"] = sig
	body["SigningCertURL"] = base + SigningCertPath

	var buf bytes.Buffer

	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // keep & in SubscribeURL readable, as SNS emits it

	if err := enc.Encode(body); err != nil {
		return "", err
	}

	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func signatureVersionOf(td *topicData) string {
	if td.info.SignatureVersion == signatureVersion2 {
		return signatureVersion2
	}

	return signatureVersion1
}

// controlMessage sends a SubscriptionConfirmation or UnsubscribeConfirmation to
// an http(s) subscription. The SubscribeURL points back at this emulator.
func (m *Mock) controlMessage(td *topicData, sub *driver.SubscriptionInfo, msgType, base string) {
	token := sub.ConfirmationToken
	if token == "" {
		// A confirmed subscription has no pending token; its UnsubscribeConfirmation
		// carries one derived from the subscription ARN so it is stable across sends.
		sum := sha256.Sum256([]byte(sub.ID))
		token = hex.EncodeToString(sum[:])
	}

	topicARN := td.info.ResourceID
	msgID := idgen.GenerateID("msg-")
	ts := m.opts.Clock.Now().UTC().Format(timestampLayout)
	subscribeURL := base + "/?Action=ConfirmSubscription&TopicArn=" + topicARN + "&Token=" + token

	text := "You have chosen to subscribe to the topic " + topicARN +
		".\nTo confirm the subscription, visit the SubscribeURL included in this message."
	if msgType == msgTypeUnsubscribe {
		text = "You have chosen to deactivate subscription " + sub.ID +
			".\nTo cancel this operation and restore the subscription, visit the SubscribeURL included in this message."
	}

	body := map[string]any{
		keyType: msgType, keyMessageID: msgID, keyToken: token, keyTopicArn: topicARN,
		keyMessage: text, keySubscribeURL: subscribeURL, keyTimestamp: ts,
	}

	fields := []field{
		{keyMessage, text}, {keyMessageID, msgID}, {keySubscribeURL, subscribeURL},
		{keyTimestamp, ts}, {keyToken, token}, {keyTopicArn, topicARN}, {keyType, msgType},
	}

	payload, err := m.signedJSON(body, fields, signatureVersionOf(td), base)
	if err != nil {
		return
	}

	d := httpDelivery{
		endpoint: sub.Endpoint, msgType: msgType, msgID: msgID, topicARN: topicARN,
		body: payload, topicName: td.info.Name,
	}
	if msgType == msgTypeUnsubscribe {
		d.subARN = sub.ID
	}

	m.sendHTTP(&d)
}

// fanOutToHTTP POSTs a Notification to every confirmed http(s) subscription
// whose filter policy accepts the publish.
func (m *Mock) fanOutToHTTP(ctx context.Context, td *topicData, msgID string, input *driver.PublishInput) {
	base := baseURL(ctx, arnRegion(td.info.ResourceID, m.opts.Region))

	for _, sub := range td.subscriptions.All() {
		if !isHTTPProtocol(sub.Protocol) || sub.Status != statusConfirmed || sub.Endpoint == "" {
			continue
		}

		if !subscriptionAccepts(&sub, input) {
			continue
		}

		message := resolveProtocolMessage(input, sub.Protocol)

		d := httpDelivery{
			endpoint: sub.Endpoint, msgType: msgTypeNotification, msgID: msgID,
			topicARN: td.info.ResourceID, subARN: sub.ID, topicName: td.info.Name,
		}

		if rawDeliveryEnabled(&sub) {
			d.body, d.raw = message, true
		} else {
			body, err := m.httpNotificationBody(td, msgID, input, message, sub.ID, base)
			if err != nil {
				continue
			}

			d.body = body
		}

		m.sendHTTP(&d)
	}
}

func (m *Mock) httpNotificationBody(
	td *topicData, msgID string, input *driver.PublishInput, message, subARN, base string,
) (string, error) {
	env := m.notificationEnvelopeMap(td, msgID, input, message, subARN)
	ts := m.opts.Clock.Now().UTC().Format(timestampLayout)
	env[keyTimestamp] = ts
	env["UnsubscribeURL"] = base + "/?Action=Unsubscribe&SubscriptionArn=" + subARN

	fields := []field{{keyMessage, message}, {keyMessageID, msgID}}
	if input.Subject != "" {
		fields = append(fields, field{"Subject", input.Subject})
	}

	fields = append(fields, field{keyTimestamp, ts}, field{keyTopicArn, td.info.ResourceID},
		field{keyType, msgTypeNotification})

	return m.signedJSON(env, fields, signatureVersionOf(td), base)
}

// hasHTTPScheme reports whether an http(s) endpoint URL is well formed enough to
// POST to.
func hasHTTPScheme(protocol, endpoint string) bool {
	return strings.HasPrefix(endpoint, protocol+"://")
}
