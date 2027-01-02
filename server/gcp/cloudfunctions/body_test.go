package cloudfunctions

import (
	"reflect"
	"strings"
	"testing"

	"cloud.google.com/go/functions/apiv1/functionspb"
	v2pb "cloud.google.com/go/functions/apiv2/functionspb"
	cloudfunctions "google.golang.org/api/cloudfunctions/v1"
	cloudfunctions2 "google.golang.org/api/cloudfunctions/v2"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// TestBodyMessagesCoverSDK keeps the accepted body fields in step with Google's
// published types: every field a discovery or proto client can send is known, and
// one that holds a message is checked against that message.
func TestBodyMessagesCoverSDK(t *testing.T) {
	for name, typ := range map[string]reflect.Type{
		msgGen1Function:        reflect.TypeFor[cloudfunctions.CloudFunction](),
		msgGen2Function:        reflect.TypeFor[cloudfunctions2.Function](),
		msgCall:                reflect.TypeFor[cloudfunctions.CallFunctionRequest](),
		msgGenerateDownloadURL: reflect.TypeFor[cloudfunctions.GenerateDownloadUrlRequest](),
		msgTestIamPermissions:  reflect.TypeFor[cloudfunctions.TestIamPermissionsRequest](),
	} {
		checkSDKMessage(t, name, typ)
	}

	for name, desc := range map[string]protoreflect.MessageDescriptor{
		msgGen1Function: (&functionspb.CloudFunction{}).ProtoReflect().Descriptor(),
		msgGen2Function: (&v2pb.Function{}).ProtoReflect().Descriptor(),
	} {
		checkProtoMessage(t, name, desc)
	}
}

func checkSDKMessage(t *testing.T, name string, typ reflect.Type) {
	t.Helper()

	fields := messageFields(name)

	for i := range typ.NumField() {
		tag, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if tag == "" || tag == "-" {
			continue
		}

		ft := typ.Field(i).Type
		for ft.Kind() == reflect.Pointer || ft.Kind() == reflect.Slice {
			ft = ft.Elem()
		}

		nested, ok := fields[tag]
		isMessage := ft.Kind() == reflect.Struct && ft.Name() != "ServerResponse"

		if !ok || isMessage != (nested != "" && nested != typeDuration) {
			t.Errorf("%s.%s: known %v as %q, holds a message: %v", name, tag, ok, nested, isMessage)
			continue
		}

		if isMessage {
			checkSDKMessage(t, nested, ft)
		}
	}
}

func checkProtoMessage(t *testing.T, name string, desc protoreflect.MessageDescriptor) {
	t.Helper()

	fields := messageFields(name)

	for i := range desc.Fields().Len() {
		f := desc.Fields().Get(i)

		nested, ok := fields[f.JSONName()]
		if !ok {
			t.Errorf("%s.%s is missing", name, f.JSONName())
			continue
		}

		if nested != "" && nested != typeDuration {
			checkProtoMessage(t, nested, f.Message())
		}
	}
}
