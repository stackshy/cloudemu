package eventarc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/eventbus/driver"
)

var _ driver.EventarcResources = (*Mock)(nil)

// Channel states.
const (
	channelPending  = "PENDING"
	channelActive   = "ACTIVE"
	channelInactive = "INACTIVE"
)

// Spec field names.
const (
	fieldLabels          = "labels"
	fieldCryptoKey       = "cryptoKeyName"
	fieldChannel         = "channel"
	fieldLoggingConfig   = "loggingConfig"
	fieldCelMatch        = "celMatch"
	fieldDestinations    = "destinations"
	fieldMessageBus      = "messageBus"
	fieldDestination     = "destination"
	fieldProvider        = "provider"
	fieldActivationToken = "activationToken"
)

// wildcardLocation lists a kind across every location.
const wildcardLocation = "-"

const etagBytes = 8

type fieldType int

const (
	fieldString fieldType = iota
	fieldObject
	fieldArray
	fieldStringMap
)

// resourceKind is the request schema of one Eventarc resource kind.
type resourceKind struct {
	fields    map[string]fieldType
	required  []string
	immutable []string
	etag      bool
}

// commonFields are the fields every Eventarc Advanced resource accepts, plus
// the extra ones given.
func commonFields(extra map[string]fieldType) map[string]fieldType {
	out := map[string]fieldType{
		"displayName": fieldString,
		fieldLabels:   fieldStringMap,
		"annotations": fieldStringMap,
	}

	for k, v := range extra {
		out[k] = v
	}

	return out
}

func kindSchema(kind string) (resourceKind, bool) {
	switch kind {
	case driver.EventarcChannel:
		return resourceKind{
			fields:    map[string]fieldType{fieldProvider: fieldString, fieldCryptoKey: fieldString, fieldLabels: fieldStringMap},
			immutable: []string{fieldProvider},
		}, true
	case driver.EventarcChannelConnection:
		return resourceKind{
			fields:   map[string]fieldType{fieldChannel: fieldString, fieldActivationToken: fieldString, fieldLabels: fieldStringMap},
			required: []string{fieldChannel},
		}, true
	case driver.EventarcGoogleChannelConfig:
		return resourceKind{fields: map[string]fieldType{fieldCryptoKey: fieldString, fieldLabels: fieldStringMap}}, true
	}

	return advancedKindSchema(kind)
}

func advancedKindSchema(kind string) (resourceKind, bool) {
	switch kind {
	case driver.EventarcMessageBus:
		return resourceKind{etag: true, fields: commonFields(map[string]fieldType{
			fieldCryptoKey: fieldString, fieldLoggingConfig: fieldObject,
		})}, true
	case driver.EventarcEnrollment:
		return resourceKind{
			etag:      true,
			fields:    commonFields(map[string]fieldType{fieldCelMatch: fieldString, fieldMessageBus: fieldString, fieldDestination: fieldString}),
			required:  []string{fieldCelMatch, fieldMessageBus, fieldDestination},
			immutable: []string{fieldMessageBus},
		}, true
	case driver.EventarcPipeline:
		return resourceKind{etag: true, required: []string{fieldDestinations}, fields: commonFields(map[string]fieldType{
			fieldDestinations: fieldArray, "mediations": fieldArray, "inputPayloadFormat": fieldObject,
			"retryPolicy": fieldObject, fieldLoggingConfig: fieldObject, fieldCryptoKey: fieldString,
		})}, true
	case driver.EventarcGoogleAPISource:
		return resourceKind{etag: true, required: []string{fieldDestination}, fields: commonFields(map[string]fieldType{
			fieldDestination: fieldString, fieldCryptoKey: fieldString, fieldLoggingConfig: fieldObject,
			"organizationSubscription": fieldObject, "projectSubscriptions": fieldObject,
		})}, true
	}

	return resourceKind{}, false
}

// CreateEventarcResource validates and stores a resource.
//
//cloudemu:operation lro
func (m *Mock) CreateEventarcResource(
	_ context.Context, ref driver.EventarcRef, spec map[string]any, validateOnly bool,
) (*driver.EventarcResource, error) {
	schema, ok := kindSchema(ref.Kind)
	if !ok || ref.Kind == driver.EventarcGoogleChannelConfig {
		return nil, errors.Newf(errors.InvalidArgument, "%s cannot be created", ref.Kind)
	}

	if !ValidResourceID(ref.ID) {
		return nil, errors.Newf(errors.InvalidArgument, "invalid resource id %q", ref.ID)
	}

	if err := checkSpec(&schema, spec); err != nil {
		return nil, err
	}

	m.resMu.Lock()
	defer m.resMu.Unlock()

	name := ref.Name()
	if m.resources.Has(name) {
		return nil, errors.Newf(errors.AlreadyExists, "Resource '%s' already exists", name)
	}

	res := m.newResource(ref, spec)
	if err := m.checkRefs(res); err != nil {
		return nil, err
	}

	if schema.etag {
		res.Etag = etagOf(res)
	}

	if ref.Kind == driver.EventarcChannel {
		initChannel(res)
	}

	if !validateOnly {
		m.resources.Set(name, res)
		m.setChannelState(res, channelActive)
	}

	return publicResource(res), nil
}

func (m *Mock) newResource(ref driver.EventarcRef, spec map[string]any) *driver.EventarcResource {
	now := m.opts.Clock.Now().UTC().Format(time.RFC3339Nano)

	return &driver.EventarcResource{Ref: ref, Spec: cloneSpec(spec), UID: idgen.UUID(), CreateTime: now, UpdateTime: now}
}

// initChannel fills a new channel's output fields. A channel for a provider
// waits for the provider to connect with the activation token; a channel for
// custom events is usable at once.
func initChannel(res *driver.EventarcResource) {
	res.PubsubTopic = "projects/" + res.Ref.Project + "/topics/" +
		TransportName("channel-"+res.Ref.Location+"-"+res.Ref.ID, res.UID)
	res.State = channelActive

	if str(res.Spec, fieldProvider) != "" {
		res.State = channelPending
		res.ActivationToken = idgen.UUID()
	}
}

// setChannelState moves the local channel a connection names to state.
func (m *Mock) setChannelState(res *driver.EventarcResource, state string) {
	if res.Ref.Kind != driver.EventarcChannelConnection {
		return
	}

	ch, ok := m.resources.Get(str(res.Spec, fieldChannel))
	if !ok || str(ch.Spec, fieldProvider) == "" {
		return
	}

	updated := *ch
	updated.State = state
	updated.UpdateTime = m.opts.Clock.Now().UTC().Format(time.RFC3339Nano)
	m.resources.Set(ch.Ref.Name(), &updated)
}

// channelConnected reports whether a connection to the channel remains. The
// caller holds resMu.
func (m *Mock) channelConnected(channel string) bool {
	for _, res := range m.resources.All() {
		if res.Ref.Kind == driver.EventarcChannelConnection && str(res.Spec, fieldChannel) == channel {
			return true
		}
	}

	return false
}

// checkRefs validates the resources a new or updated resource names. The caller
// holds resMu.
func (m *Mock) checkRefs(res *driver.EventarcResource) error {
	switch res.Ref.Kind {
	case driver.EventarcChannel:
		if p := str(res.Spec, fieldProvider); p != "" && !strings.Contains(p, "/providers/") {
			return errors.Newf(errors.InvalidArgument, "invalid provider %q", p)
		}
	case driver.EventarcChannelConnection:
		return m.checkActivation(res)
	case driver.EventarcEnrollment:
		if err := m.mustExist(str(res.Spec, fieldMessageBus), driver.EventarcMessageBus); err != nil {
			return err
		}

		return m.mustExist(str(res.Spec, fieldDestination), driver.EventarcPipeline)
	case driver.EventarcGoogleAPISource:
		return m.mustExist(str(res.Spec, fieldDestination), driver.EventarcMessageBus)
	case driver.EventarcPipeline:
		return checkPipeline(res.Spec)
	}

	return nil
}

func (m *Mock) mustExist(name, kind string) error {
	res, ok := m.resources.Get(name)
	if !ok || res.Ref.Kind != kind {
		return errors.Newf(errors.NotFound, "Resource '%s' was not found", name)
	}

	return nil
}

// checkActivation checks the activation token of a connection to a channel this
// emulator holds. The channel reference is weak, so an unknown one is accepted.
func (m *Mock) checkActivation(res *driver.EventarcResource) error {
	ch, ok := m.resources.Get(str(res.Spec, fieldChannel))
	if !ok || ch.ActivationToken == "" {
		return nil
	}

	if str(res.Spec, fieldActivationToken) != ch.ActivationToken {
		return errors.New(errors.InvalidArgument, "invalid activation token for the channel")
	}

	return nil
}

func checkPipeline(spec map[string]any) error {
	if d, _ := spec[fieldDestinations].([]any); len(d) != 1 {
		return errors.New(errors.InvalidArgument, "a pipeline needs exactly one destination")
	}

	if med, _ := spec["mediations"].([]any); len(med) > 1 {
		return errors.New(errors.InvalidArgument, "a pipeline supports at most one mediation")
	}

	return nil
}

// GetEventarcResource returns one resource. GoogleChannelConfig always exists.
func (m *Mock) GetEventarcResource(_ context.Context, ref driver.EventarcRef) (*driver.EventarcResource, error) {
	res, ok := m.resources.Get(ref.Name())
	if !ok {
		if ref.Kind == driver.EventarcGoogleChannelConfig {
			return &driver.EventarcResource{Ref: ref, Spec: map[string]any{}}, nil
		}

		return nil, errors.Newf(errors.NotFound, "Resource '%s' was not found", ref.Name())
	}

	return publicResource(res), nil
}

// ListEventarcResources lists one kind in a project and location.
func (m *Mock) ListEventarcResources(_ context.Context, ref driver.EventarcRef) ([]driver.EventarcResource, error) {
	out := []driver.EventarcResource{}

	for _, res := range m.resources.SortedValues() {
		if res.Ref.Kind != ref.Kind || res.Ref.Project != ref.Project {
			continue
		}

		if ref.Location != wildcardLocation && res.Ref.Location != ref.Location {
			continue
		}

		out = append(out, *publicResource(res))
	}

	return out, nil
}

// UpdateEventarcResource applies a field-masked update.
//
//cloudemu:operation lro
func (m *Mock) UpdateEventarcResource(
	_ context.Context, ref driver.EventarcRef, spec map[string]any, mask []string, validateOnly bool,
) (*driver.EventarcResource, error) {
	schema, ok := kindSchema(ref.Kind)
	if !ok || ref.Kind == driver.EventarcChannelConnection {
		return nil, errors.Newf(errors.InvalidArgument, "%s cannot be updated", ref.Kind)
	}

	if err := checkTypes(&schema, spec); err != nil {
		return nil, err
	}

	m.resMu.Lock()
	defer m.resMu.Unlock()

	cur, err := m.current(ref)
	if err != nil {
		return nil, err
	}

	merged := cloneSpec(cur.Spec)
	if err := applyMask(&schema, merged, spec, mask); err != nil {
		return nil, err
	}

	updated := *cur
	updated.Spec = merged

	if err := checkRequired(&schema, updated.Spec); err != nil {
		return nil, err
	}

	if err := m.checkRefs(&updated); err != nil {
		return nil, err
	}

	updated.UpdateTime = m.opts.Clock.Now().UTC().Format(time.RFC3339Nano)
	if schema.etag {
		updated.Etag = etagOf(&updated)
	}

	if !validateOnly {
		m.resources.Set(ref.Name(), &updated)
	}

	return publicResource(&updated), nil
}

// current returns the stored resource. The Google channel config of a location
// always exists, so a missing one reads as empty.
func (m *Mock) current(ref driver.EventarcRef) (*driver.EventarcResource, error) {
	if cur, ok := m.resources.Get(ref.Name()); ok {
		return cur, nil
	}

	if ref.Kind != driver.EventarcGoogleChannelConfig {
		return nil, errors.Newf(errors.NotFound, "Resource '%s' was not found", ref.Name())
	}

	return &driver.EventarcResource{Ref: ref, Spec: map[string]any{}}, nil
}

func applyMask(schema *resourceKind, dst, src map[string]any, mask []string) error {
	if len(mask) == 0 || slices.Contains(mask, "*") {
		mask = make([]string, 0, len(src))
		for k := range src {
			mask = append(mask, k)
		}
	}

	for _, field := range mask {
		top, _, _ := strings.Cut(field, ".")
		if _, ok := schema.fields[top]; !ok {
			return errors.Newf(errors.InvalidArgument, "invalid update_mask field %q", field)
		}

		if slices.Contains(schema.immutable, top) && fmt.Sprint(src[top]) != fmt.Sprint(dst[top]) {
			return errors.Newf(errors.InvalidArgument, "field %q is immutable", top)
		}

		if v, ok := src[top]; ok {
			dst[top] = v
		} else {
			delete(dst, top)
		}
	}

	return nil
}

// DeleteEventarcResource removes a resource.
//
//cloudemu:operation lro
func (m *Mock) DeleteEventarcResource(
	_ context.Context, ref driver.EventarcRef, etag string, validateOnly bool,
) (*driver.EventarcResource, error) {
	m.resMu.Lock()
	defer m.resMu.Unlock()

	res, ok := m.resources.Get(ref.Name())
	if !ok {
		return nil, errors.Newf(errors.NotFound, "Resource '%s' was not found", ref.Name())
	}

	if etag != "" && etag != res.Etag {
		return nil, errors.Newf(errors.FailedPrecondition, "etag mismatch for '%s'", ref.Name())
	}

	if !validateOnly {
		m.resources.Delete(ref.Name())

		// A provider that disconnects leaves the channel unable to receive
		// events, unless another connection still serves it.
		if !m.channelConnected(str(res.Spec, fieldChannel)) {
			m.setChannelState(res, channelInactive)
		}
	}

	return publicResource(res), nil
}

// publicResource copies res without the input-only activation token a
// connection was created with.
func publicResource(res *driver.EventarcResource) *driver.EventarcResource {
	spec := cloneSpec(res.Spec)
	if res.Ref.Kind == driver.EventarcChannelConnection {
		delete(spec, fieldActivationToken)
	}

	out := *res
	out.Spec = spec

	return &out
}

func checkSpec(schema *resourceKind, spec map[string]any) error {
	if err := checkTypes(schema, spec); err != nil {
		return err
	}

	return checkRequired(schema, spec)
}

func checkTypes(schema *resourceKind, spec map[string]any) error {
	for k, v := range spec {
		want, ok := schema.fields[k]
		if !ok {
			return errors.Newf(errors.InvalidArgument, "unknown field %q", k)
		}

		if !hasType(v, want) {
			return errors.Newf(errors.InvalidArgument, "invalid value for field %q", k)
		}
	}

	return nil
}

func hasType(v any, want fieldType) bool {
	switch t := v.(type) {
	case nil:
		return true
	case string:
		return want == fieldString
	case []any:
		return want == fieldArray
	case map[string]any:
		if want != fieldStringMap {
			return want == fieldObject
		}

		for _, e := range t {
			if _, ok := e.(string); !ok {
				return false
			}
		}

		return true
	default:
		return false
	}
}

func checkRequired(schema *resourceKind, spec map[string]any) error {
	for _, f := range schema.required {
		if v, ok := spec[f]; !ok || v == nil || v == "" {
			return errors.Newf(errors.InvalidArgument, "field %q is required", f)
		}
	}

	return nil
}

func str(spec map[string]any, key string) string {
	s, _ := spec[key].(string)
	return s
}

// cloneSpec deep-copies a decoded JSON object.
func cloneSpec(spec map[string]any) map[string]any {
	out := map[string]any{}

	b, err := json.Marshal(spec)
	if err != nil {
		return out
	}

	if err := json.Unmarshal(b, &out); err != nil || out == nil {
		return map[string]any{}
	}

	return out
}

func etagOf(res *driver.EventarcResource) string {
	b, err := json.Marshal(res.Spec)
	if err != nil {
		return ""
	}

	sum := sha256.Sum256(append(b, res.UID+res.UpdateTime...))

	return fmt.Sprintf("%x", sum[:etagBytes])
}

const (
	maxResourceIDLen = 63
	suffixModulus    = 1000
)

// ValidResourceID reports whether id can name an Eventarc resource: a letter
// followed by letters, digits or hyphens, at most 63 characters, not ending in
// a hyphen.
func ValidResourceID(id string) bool {
	if id == "" || len(id) > maxResourceIDLen || strings.HasSuffix(id, "-") {
		return false
	}

	for i, c := range id {
		if !isLetter(c) && (i == 0 || (c != '-' && (c < '0' || c > '9'))) {
			return false
		}
	}

	return true
}

func isLetter(c rune) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// TransportName builds the id of a Pub/Sub topic or subscription Eventarc
// manages: "eventarc-<base>-<3 digits>", the digits derived from the owner uid.
func TransportName(base, uid string) string {
	sum := sha256.Sum256([]byte(uid))
	n := (int(sum[0])<<8 | int(sum[1])) % suffixModulus

	return fmt.Sprintf("eventarc-%s-%03d", base, n)
}
