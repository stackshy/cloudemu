package kubernetes

import (
	"bytes"
	"encoding/json"

	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
)

// jsonBody is the request body in JSON. kubectl and client-go send built-in
// kinds as protobuf on writes (their Accept header still allows JSON, which is
// why reads worked while writes arrived protobuf-framed). Convert them rather
// than rejecting: kubectl does NOT retry a write as JSON on 415. It surfaces
// the error, so a 415 here means `kubectl create/scale/apply` simply cannot
// write to the emulator.
func jsonBody(body []byte) ([]byte, error) {
	// Kubernetes protobuf frames begin with the magic prefix "k8s\x00".
	if !bytes.HasPrefix(body, protobufMagic) {
		return body, nil
	}

	// The client-go scheme's recognizing deserializer unwraps the
	// runtime.Unknown envelope and produces the typed object. Responses stay
	// JSON: the callers' Accept header includes application/json, so no
	// protobuf encoder is needed.
	obj, gvk, err := clientgoscheme.Codecs.UniversalDeserializer().Decode(body, nil, nil)
	if err != nil {
		return nil, badRequest("k8s api: decode protobuf body: " + err.Error())
	}

	// The envelope names the kind; the object's own TypeMeta may be empty.
	if gvk != nil {
		obj.GetObjectKind().SetGroupVersionKind(*gvk)
	}

	out, err := json.Marshal(obj)
	if err != nil {
		return nil, badRequest("k8s api: convert protobuf object: " + err.Error())
	}

	return out, nil
}

// protobufMagic is the 4-byte prefix on every Kubernetes protobuf frame
// (k8s.io/apimachinery/pkg/runtime.protoEncodingPrefix).
//
//nolint:gochecknoglobals // fixed protocol constant; []byte can't be a const.
var protobufMagic = []byte{'k', '8', 's', 0x00}
