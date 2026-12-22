package kinesisvideo_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	kv "github.com/aws/aws-sdk-go-v2/service/kinesisvideo"
	kvtypes "github.com/aws/aws-sdk-go-v2/service/kinesisvideo/types"
)

// requireSDKError checks the typed exception and that it arrived as a 400.
func requireSDKError[T error](t *testing.T, op string, err error) {
	t.Helper()

	var want T
	if !errors.As(err, &want) {
		t.Fatalf("%s: got %v, want %T", op, err, want)
	}

	var resp *awshttp.ResponseError
	if !errors.As(err, &resp) || resp.HTTPStatusCode() != http.StatusBadRequest {
		t.Fatalf("%s: got %v, want status 400", op, err)
	}
}

func createStreamAndChannel(t *testing.T, c *kv.Client) (stream *kvtypes.StreamInfo, channelARN *string) {
	t.Helper()

	ctx := context.Background()

	if _, err := c.CreateStream(ctx, &kv.CreateStreamInput{StreamName: aws.String("cam")}); err != nil {
		t.Fatalf("CreateStream: %v", err)
	}

	ch, err := c.CreateSignalingChannel(ctx, &kv.CreateSignalingChannelInput{ChannelName: aws.String("sig")})
	if err != nil {
		t.Fatalf("CreateSignalingChannel: %v", err)
	}

	return describeStream(t, c, "cam"), ch.ChannelARN
}

func TestSDKVersionMismatch(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	stream, channelARN := createStreamAndChannel(t, c)
	stale := aws.String("stale")

	_, err := c.UpdateStream(ctx, &kv.UpdateStreamInput{StreamARN: stream.StreamARN, CurrentVersion: stale})
	requireSDKError[*kvtypes.VersionMismatchException](t, "UpdateStream", err)

	_, err = c.UpdateDataRetention(ctx, &kv.UpdateDataRetentionInput{
		StreamARN: stream.StreamARN, CurrentVersion: stale, DataRetentionChangeInHours: aws.Int32(1),
		Operation: kvtypes.UpdateDataRetentionOperationIncreaseDataRetention,
	})
	requireSDKError[*kvtypes.VersionMismatchException](t, "UpdateDataRetention", err)

	_, err = c.UpdateSignalingChannel(ctx, &kv.UpdateSignalingChannelInput{ChannelARN: channelARN, CurrentVersion: stale})
	requireSDKError[*kvtypes.VersionMismatchException](t, "UpdateSignalingChannel", err)

	_, err = c.DeleteStream(ctx, &kv.DeleteStreamInput{StreamARN: stream.StreamARN, CurrentVersion: stale})
	requireSDKError[*kvtypes.VersionMismatchException](t, "DeleteStream", err)

	_, err = c.DeleteSignalingChannel(ctx, &kv.DeleteSignalingChannelInput{ChannelARN: channelARN, CurrentVersion: stale})
	requireSDKError[*kvtypes.VersionMismatchException](t, "DeleteSignalingChannel", err)

	// Without a version the delete operations are not guarded.
	if _, err = c.DeleteStream(ctx, &kv.DeleteStreamInput{StreamARN: stream.StreamARN}); err != nil {
		t.Fatalf("DeleteStream without version: %v", err)
	}

	if _, err = c.DeleteSignalingChannel(ctx, &kv.DeleteSignalingChannelInput{ChannelARN: channelARN}); err != nil {
		t.Fatalf("DeleteSignalingChannel without version: %v", err)
	}
}

func TestSDKTagLimits(t *testing.T) {
	c := newClient(t)
	ctx := context.Background()
	stream, channelARN := createStreamAndChannel(t, c)

	tagMap := map[string]string{}
	tagList := []kvtypes.Tag{}

	for i := range 51 {
		key := fmt.Sprintf("k%d", i)
		tagMap[key] = "v"
		tagList = append(tagList, kvtypes.Tag{Key: aws.String(key), Value: aws.String("v")})
	}

	_, err := c.TagStream(ctx, &kv.TagStreamInput{StreamARN: stream.StreamARN, Tags: tagMap})
	requireSDKError[*kvtypes.TagsPerResourceExceededLimitException](t, "TagStream", err)

	_, err = c.TagResource(ctx, &kv.TagResourceInput{ResourceARN: channelARN, Tags: tagList})
	requireSDKError[*kvtypes.TagsPerResourceExceededLimitException](t, "TagResource", err)

	_, err = c.CreateStream(ctx, &kv.CreateStreamInput{StreamName: aws.String("many"), Tags: tagMap})
	requireSDKError[*kvtypes.TagsPerResourceExceededLimitException](t, "CreateStream", err)

	_, err = c.CreateSignalingChannel(ctx, &kv.CreateSignalingChannelInput{ChannelName: aws.String("many"), Tags: tagList})
	requireSDKError[*kvtypes.TagsPerResourceExceededLimitException](t, "CreateSignalingChannel", err)

	// Repeated keys count as list items.
	repeated := make([]kvtypes.Tag, 51)
	for i := range repeated {
		repeated[i] = kvtypes.Tag{Key: aws.String("same"), Value: aws.String("v")}
	}

	_, err = c.TagResource(ctx, &kv.TagResourceInput{ResourceARN: channelARN, Tags: repeated})
	requireSDKError[*kvtypes.TagsPerResourceExceededLimitException](t, "TagResource with a repeated key", err)

	_, err = c.CreateSignalingChannel(ctx, &kv.CreateSignalingChannelInput{ChannelName: aws.String("many"), Tags: repeated})
	requireSDKError[*kvtypes.TagsPerResourceExceededLimitException](t, "CreateSignalingChannel with a repeated key", err)

	if _, err = c.TagResource(ctx, &kv.TagResourceInput{ResourceARN: channelARN, Tags: repeated[:50]}); err != nil {
		t.Fatalf("TagResource with 50 items: %v", err)
	}

	_, err = c.TagStream(ctx, &kv.TagStreamInput{StreamARN: stream.StreamARN, Tags: map[string]string{}})
	requireSDKError[*kvtypes.InvalidArgumentException](t, "TagStream without tags", err)

	_, err = c.TagResource(ctx, &kv.TagResourceInput{ResourceARN: channelARN, Tags: []kvtypes.Tag{}})
	requireSDKError[*kvtypes.InvalidArgumentException](t, "TagResource without tags", err)

	_, err = c.UntagStream(ctx, &kv.UntagStreamInput{StreamARN: stream.StreamARN, TagKeyList: []string{}})
	requireSDKError[*kvtypes.InvalidArgumentException](t, "UntagStream without keys", err)

	_, err = c.UntagResource(ctx, &kv.UntagResourceInput{ResourceARN: channelARN, TagKeyList: []string{}})
	requireSDKError[*kvtypes.InvalidArgumentException](t, "UntagResource without keys", err)
}

// TestMissingCurrentVersion sends raw requests, since the SDK refuses to send
// an update without CurrentVersion.
func TestMissingCurrentVersion(t *testing.T) {
	h := newHandler(t)

	send := func(path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, post(path, body))

		return w
	}

	if w := send("/createStream", `{"StreamName":"cam"}`); w.Code != http.StatusOK {
		t.Fatalf("createStream: %d", w.Code)
	}

	channelARN := "arn:aws:kinesisvideo:us-east-1:000000000000:channel/sig/1700000000"

	if w := send("/createSignalingChannel", `{"ChannelName":"sig"}`); w.Code != http.StatusOK {
		t.Fatalf("createSignalingChannel: %d", w.Code)
	}

	for path, body := range map[string]string{
		"/updateStream":           `{"StreamName":"cam","DeviceName":"d"}`,
		"/updateDataRetention":    `{"StreamName":"cam","Operation":"INCREASE_DATA_RETENTION","DataRetentionChangeInHours":1}`,
		"/updateSignalingChannel": `{"ChannelARN":"` + channelARN + `","SingleMasterConfiguration":{"MessageTtlSeconds":90}}`,
	} {
		w := send(path, body)
		if got := w.Header().Get("X-Amzn-Errortype"); w.Code != http.StatusBadRequest || got != "InvalidArgumentException" {
			t.Errorf("%s: %d %q, want 400 InvalidArgumentException", path, w.Code, got)
		}
	}
}
