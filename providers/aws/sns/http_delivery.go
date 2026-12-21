package sns

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/endpointctx"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
)

const (
	protocolHTTP  = "http"
	protocolHTTPS = "https"

	// httpDeliveryTimeout bounds one POST to a subscriber (real SNS allows 15s).
	httpDeliveryTimeout = 5 * time.Second
	// httpDeliveryAttempts and httpRetryDelay are a simplified delivery policy:
	// retryable failures (network errors, 5xx, 429) are retried a couple of
	// times with a short linear backoff instead of the real 3 retries 20s apart.
	httpDeliveryAttempts = 3
	httpRetryDelay       = 200 * time.Millisecond
	// maxInflightHTTP caps concurrent outbound deliveries; more wait for a slot.
	maxInflightHTTP = 32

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
	httpSem    chan struct{}
	endpoint   struct {
		mu  sync.RWMutex
		url string
	}
	signerOnce sync.Once
	signer     *messageSigner
	signerErr  error
}

func newHTTPState() httpState {
	return httpState{httpClient: defaultHTTPClient(), httpSem: make(chan struct{}, maxInflightHTTP)}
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

// baseURL is the endpoint links handed to subscribers point at. It is the URL
// the caller reached the emulator on (remembered from the latest request that
// carried one), or the regional SNS endpoint for typed-API use, where no
// request exists.
func (m *Mock) baseURL(ctx context.Context, region string) string {
	if u, ok := endpointctx.From(ctx); ok {
		m.endpoint.mu.Lock()
		m.endpoint.url = u
		m.endpoint.mu.Unlock()

		return u
	}

	m.endpoint.mu.RLock()
	defer m.endpoint.mu.RUnlock()

	if m.endpoint.url != "" {
		return m.endpoint.url
	}

	return "https://sns." + region + ".amazonaws.com"
}

// httpDelivery is one message to POST to one http(s) subscription.
type httpDelivery struct {
	endpoint, msgType, msgID, topicARN, subARN, body string
	raw                                              bool
	topicName                                        string
}

// send runs the delivery asynchronously so a slow or dead subscriber never
// blocks the caller or holds a provider lock; failures only show up as metrics.
func (m *Mock) sendHTTP(d httpDelivery) {
	go func() {
		m.httpSem <- struct{}{}

		defer func() { <-m.httpSem }()

		ok := m.postWithRetry(d)

		if d.msgType != msgTypeNotification {
			return
		}

		metric := metricNotificationsDelivered
		if !ok {
			metric = metricNotificationsFailed
		}

		m.emitMetric(metric, 1, "Count", map[string]string{"TopicName": d.topicName})
	}()
}

func (m *Mock) postWithRetry(d httpDelivery) bool {
	for attempt := 1; attempt <= httpDeliveryAttempts; attempt++ {
		retry, ok := m.post(d)
		if ok || !retry {
			return ok
		}

		if attempt < httpDeliveryAttempts {
			time.Sleep(time.Duration(attempt) * httpRetryDelay)
		}
	}

	return false
}

// post makes one attempt. retry reports whether a failure is retryable (network
// error, 5xx or 429); every other non-2xx status is a permanent failure.
func (m *Mock) post(d httpDelivery) (retry, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), httpDeliveryTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewReader([]byte(d.body)))
	if err != nil {
		return false, false
	}

	req.Header.Set("Content-Type", httpContentType)
	req.Header.Set("User-Agent", httpUserAgent)
	req.Header.Set(snsMessageTypeHeader, d.msgType)
	req.Header.Set(snsMessageIDHeader, d.msgID)
	req.Header.Set(snsTopicHeader, d.topicARN)

	if d.subARN != "" {
		req.Header.Set(snsSubscriptionHeader, d.subARN)
	}

	if d.raw {
		req.Header.Set(snsRawHeader, "true")
	}

	resp, err := m.httpClient.Do(req)
	if err != nil {
		return true, false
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
		t, err := idgen.SNSConfirmationToken()
		if err != nil {
			return
		}

		token = t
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
		"Type": msgType, "MessageId": msgID, "Token": token, "TopicArn": topicARN,
		"Message": text, "SubscribeURL": subscribeURL, "Timestamp": ts,
	}

	fields := []field{
		{"Message", text}, {"MessageId", msgID}, {"SubscribeURL", subscribeURL},
		{"Timestamp", ts}, {"Token", token}, {"TopicArn", topicARN}, {"Type", msgType},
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

	m.sendHTTP(d)
}

// fanOutToHTTP POSTs a Notification to every confirmed http(s) subscription
// whose filter policy accepts the publish.
func (m *Mock) fanOutToHTTP(ctx context.Context, td *topicData, msgID string, input *driver.PublishInput) {
	base := m.baseURL(ctx, arnRegion(td.info.ResourceID, m.opts.Region))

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

		m.sendHTTP(d)
	}
}

func (m *Mock) httpNotificationBody(
	td *topicData, msgID string, input *driver.PublishInput, message, subARN, base string,
) (string, error) {
	env := m.notificationEnvelopeMap(td, msgID, input, message, subARN)
	ts := m.opts.Clock.Now().UTC().Format(timestampLayout)
	env["Timestamp"] = ts
	env["UnsubscribeURL"] = base + "/?Action=Unsubscribe&SubscriptionArn=" + subARN

	fields := []field{{"Message", message}, {"MessageId", msgID}}
	if input.Subject != "" {
		fields = append(fields, field{"Subject", input.Subject})
	}

	fields = append(fields, field{"Timestamp", ts}, field{"TopicArn", td.info.ResourceID},
		field{"Type", msgTypeNotification})

	return m.signedJSON(env, fields, signatureVersionOf(td), base)
}

// hasHTTPScheme reports whether an http(s) endpoint URL is well formed enough to
// POST to.
func hasHTTPScheme(protocol, endpoint string) bool {
	return strings.HasPrefix(endpoint, protocol+"://")
}
