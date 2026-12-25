package kubernetes

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"

	"github.com/stackshy/cloudemu/v2/server/wire/k8sstatus"
)

// readJSON decodes the request body into v. Returns false (and writes a 400
// Status response) if decoding fails so callers can early-return.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		k8sstatus.WriteBadRequest(w, "k8s api: read body: "+err.Error())

		return false
	}

	if err := DecodeObject(body, v); err != nil {
		k8sstatus.WriteError(w, err)

		return false
	}

	return true
}

// DecodeObject decodes a JSON or Kubernetes protobuf request body into v.
// kubectl and client-go send built-in kinds as protobuf on writes (their
// Accept header still allows JSON, which is why reads worked while writes
// arrived protobuf-framed). Decode them rather than rejecting: kubectl does
// NOT retry a write as JSON on 415. It surfaces the error, so a 415 here
// means `kubectl create/scale/apply` simply cannot write to the emulator.
func DecodeObject(body []byte, v any) error {
	// Kubernetes protobuf frames begin with the magic prefix "k8s\x00".
	if bytes.HasPrefix(body, protobufMagic) {
		return decodeProtobufBody(body, v)
	}

	if err := json.Unmarshal(body, v); err != nil {
		return badRequest("k8s api: decode body: " + err.Error())
	}

	return nil
}

// protobufMagic is the 4-byte prefix on every Kubernetes protobuf frame
// (k8s.io/apimachinery/pkg/runtime.protoEncodingPrefix).
//
//nolint:gochecknoglobals // fixed protocol constant; []byte can't be a const.
var protobufMagic = []byte{'k', '8', 's', 0x00}

// decodeProtobufBody decodes a Kubernetes protobuf-framed request body into v.
//
// kubectl and client-go send built-in kinds as protobuf on writes. The
// client-go scheme's recognizing deserializer unwraps the runtime.Unknown
// envelope and produces the typed object; the typed handlers decode straight
// into their object, while the registry handlers (which work in unstructured)
// get the decoded object converted. Responses stay JSON: the callers' Accept
// header includes application/json, so no protobuf encoder is needed.
func decodeProtobufBody(body []byte, v any) error {
	obj, gvk, err := clientgoscheme.Codecs.UniversalDeserializer().Decode(body, nil, typedTarget(v))
	if err != nil {
		return badRequest("k8s api: decode protobuf body: " + err.Error())
	}

	dst, ok := v.(*unstructured.Unstructured)
	if !ok {
		// A concrete typed object (e.g. *corev1.Pod) was decoded in place.
		return nil
	}

	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return badRequest("k8s api: convert protobuf object: " + err.Error())
	}

	dst.Object = m
	// ToUnstructured omits apiVersion/kind when the source object's TypeMeta is
	// empty; restore them from the envelope's GVK so the registry stores a fully
	// self-describing object.
	if gvk != nil {
		dst.SetAPIVersion(gvk.GroupVersion().String())
		dst.SetKind(gvk.Kind)
	}

	return nil
}

// typedTarget returns v as the in-place decode target when it is a concrete
// typed object, or nil for unstructured: protobuf can't decode into
// unstructured, so we let the deserializer allocate the typed object from the
// scheme and convert it afterwards.
func typedTarget(v any) runtime.Object {
	if _, ok := v.(*unstructured.Unstructured); ok {
		return nil
	}

	if o, ok := v.(runtime.Object); ok {
		return o
	}

	return nil
}
