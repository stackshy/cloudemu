package kinesisvideo_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
	"github.com/stackshy/cloudemu/v2/providers/aws/kinesisvideo"
	"github.com/stackshy/cloudemu/v2/services/kinesisvideo/driver"
)

func requireException(t *testing.T, err error, want string) {
	t.Helper()

	var apiErr *driver.APIError
	if !errors.As(err, &apiErr) || apiErr.Exception != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}

// numberedTags returns the tags k<from>..k<to>.
func numberedTags(from, to int) map[string]string {
	out := map[string]string{}
	for i := from; i <= to; i++ {
		out[fmt.Sprintf("k%d", i)] = "v"
	}

	return out
}

func tagList(tags map[string]string) []driver.Tag {
	out := make([]driver.Tag, 0, len(tags))
	for k, v := range tags {
		out = append(out, driver.Tag{Key: k, Value: v})
	}

	return out
}

func tagKeys(tags map[string]string) []string {
	out := make([]string, 0, len(tags))
	for k := range tags {
		out = append(out, k)
	}

	return out
}

func createChannel(t *testing.T, m *kinesisvideo.Mock, name string) *driver.ChannelInfo {
	t.Helper()

	out, err := m.CreateSignalingChannel(context.Background(), &driver.CreateChannelInput{ChannelName: name})
	requireNoError(t, err)

	return out
}

func TestCurrentVersionGuard(t *testing.T) {
	ctx := context.Background()
	ttl := int32(90)

	ops := []struct {
		name     string
		required bool
		call     func(m *kinesisvideo.Mock, streamARN, channelARN, version string) error
	}{
		{"UpdateStream", true, func(m *kinesisvideo.Mock, streamARN, _, version string) error {
			return m.UpdateStream(ctx, &driver.UpdateStreamInput{StreamARN: streamARN, CurrentVersion: version, DeviceName: "dev2"})
		}},
		{"UpdateDataRetention", true, func(m *kinesisvideo.Mock, streamARN, _, version string) error {
			return m.UpdateDataRetention(ctx, &driver.UpdateDataRetentionInput{
				StreamARN: streamARN, CurrentVersion: version,
				Operation: driver.OperationIncreaseDataRetention, DataRetentionChangeInHours: 1,
			})
		}},
		{"UpdateSignalingChannel", true, func(m *kinesisvideo.Mock, _, channelARN, version string) error {
			return m.UpdateSignalingChannel(ctx, &driver.UpdateChannelInput{
				ChannelARN: channelARN, CurrentVersion: version,
				SingleMasterConfiguration: &driver.SingleMasterConfiguration{MessageTTLSeconds: &ttl},
			})
		}},
		{"DeleteStream", false, func(m *kinesisvideo.Mock, streamARN, _, version string) error {
			return m.DeleteStream(ctx, driver.StreamRef{StreamARN: streamARN}, version)
		}},
		{"DeleteSignalingChannel", false, func(m *kinesisvideo.Mock, _, channelARN, version string) error {
			return m.DeleteSignalingChannel(ctx, channelARN, version)
		}},
	}

	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			m := newMock()
			s := createStream(t, m, "cam")
			c := createChannel(t, m, "sig")

			requireUnchanged := func() {
				t.Helper()

				gotS, err := m.DescribeStream(ctx, driver.StreamRef{StreamName: "cam"})
				requireNoError(t, err)

				gotC, err := m.DescribeSignalingChannel(ctx, driver.ChannelRef{ChannelName: "sig"})
				requireNoError(t, err)

				if !reflect.DeepEqual(gotS, s) || !reflect.DeepEqual(gotC, c) {
					t.Fatalf("refused request changed state: %+v %+v", gotS, gotC)
				}
			}

			err := op.call(m, s.StreamARN, c.ChannelARN, "stale")
			requireException(t, err, "VersionMismatchException")

			if !cerrors.IsFailedPrecondition(err) {
				t.Fatalf("code of %v, want FailedPrecondition", err)
			}

			requireUnchanged()

			err = op.call(m, s.StreamARN, c.ChannelARN, "")
			if !op.required {
				requireNoError(t, err)

				return
			}

			requireException(t, err, driver.ExInvalidArgument)
			requireUnchanged()

			version := s.Version
			if op.name == "UpdateSignalingChannel" {
				version = c.Version
			}

			requireNoError(t, op.call(m, s.StreamARN, c.ChannelARN, version))
		})
	}
}

func TestTagLimit(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	createStream(t, m, "by-name") // carries the tag "a"
	byARN, err := m.CreateStream(ctx, &driver.CreateStreamInput{StreamName: "by-arn", Tags: numberedTags(0, 0)})
	requireNoError(t, err)

	channel := createChannel(t, m, "sig")
	requireNoError(t, m.TagResource(ctx, channel.ChannelARN, numberedTags(0, 0)))

	ref := driver.StreamRef{StreamName: "by-name"}

	cases := []struct {
		name string
		tag  func(tags map[string]string) error
		list func() (map[string]string, string, error)
	}{
		{"TagStream", func(tags map[string]string) error { return m.TagStream(ctx, ref, tags) },
			func() (map[string]string, string, error) { return m.ListTagsForStream(ctx, ref, "") }},
		{"TagResource stream", func(tags map[string]string) error { return m.TagResource(ctx, byARN.StreamARN, tags) },
			func() (map[string]string, string, error) { return m.ListTagsForResource(ctx, byARN.StreamARN, "") }},
		{"TagResource channel", func(tags map[string]string) error { return m.TagResource(ctx, channel.ChannelARN, tags) },
			func() (map[string]string, string, error) { return m.ListTagsForResource(ctx, channel.ChannelARN, "") }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requireCount := func(want int) {
				t.Helper()

				tags, _, err := tc.list()
				requireNoError(t, err)

				if len(tags) != want {
					t.Fatalf("%d tags, want %d", len(tags), want)
				}
			}

			requireException(t, tc.tag(nil), driver.ExInvalidArgument)
			requireException(t, tc.tag(map[string]string{}), driver.ExInvalidArgument)
			requireException(t, tc.tag(numberedTags(1, 51)), "TagsPerResourceExceededLimitException")
			requireException(t, tc.tag(numberedTags(1, 50)), "TagsPerResourceExceededLimitException")
			requireCount(1)

			requireNoError(t, tc.tag(numberedTags(1, 49)))
			requireCount(50)
			requireException(t, tc.tag(map[string]string{"k1": "new", "k50": "v"}), "TagsPerResourceExceededLimitException")

			tags, _, err := tc.list()
			requireNoError(t, err)

			if len(tags) != 50 || tags["k1"] != "v" {
				t.Fatalf("refused request changed tags: %v", tags)
			}

			// A new value for a key the resource has is not another tag.
			requireNoError(t, tc.tag(map[string]string{"k1": "new"}))
			requireCount(50)
		})
	}
}

func TestTagLimitOnCreate(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	_, err := m.CreateStream(ctx, &driver.CreateStreamInput{StreamName: "cam", Tags: numberedTags(1, 51)})
	requireException(t, err, "TagsPerResourceExceededLimitException")

	_, err = m.CreateSignalingChannel(ctx, &driver.CreateChannelInput{ChannelName: "sig", Tags: tagList(numberedTags(1, 51))})
	requireException(t, err, "TagsPerResourceExceededLimitException")

	// The refused names are still free, and 50 tags are accepted.
	_, err = m.CreateStream(ctx, &driver.CreateStreamInput{StreamName: "cam", Tags: numberedTags(1, 50)})
	requireNoError(t, err)

	_, err = m.CreateSignalingChannel(ctx, &driver.CreateChannelInput{ChannelName: "sig", Tags: tagList(numberedTags(1, 50))})
	requireNoError(t, err)

	_, err = m.CreateSignalingChannel(ctx, &driver.CreateChannelInput{ChannelName: "untagged", Tags: []driver.Tag{}})
	requireNoError(t, err)
}

func TestUntagKeyCount(t *testing.T) {
	m := newMock()
	ctx := context.Background()
	s := createStream(t, m, "cam")
	c := createChannel(t, m, "sig")
	requireNoError(t, m.TagResource(ctx, c.ChannelARN, map[string]string{"a": "1"}))

	ref := driver.StreamRef{StreamName: "cam"}

	cases := map[string]func(keys []string) error{
		"UntagStream":           func(keys []string) error { return m.UntagStream(ctx, ref, keys) },
		"UntagResource stream":  func(keys []string) error { return m.UntagResource(ctx, s.StreamARN, keys) },
		"UntagResource channel": func(keys []string) error { return m.UntagResource(ctx, c.ChannelARN, keys) },
	}

	for name, untag := range cases {
		t.Run(name, func(t *testing.T) {
			requireException(t, untag(nil), driver.ExInvalidArgument)
			requireException(t, untag(append(tagKeys(numberedTags(1, 50)), "a")), driver.ExInvalidArgument)

			for _, arn := range []string{s.StreamARN, c.ChannelARN} {
				tags, _, err := m.ListTagsForResource(ctx, arn, "")
				requireNoError(t, err)

				if tags["a"] != "1" {
					t.Fatalf("refused untag removed a tag: %v", tags)
				}
			}

			requireNoError(t, untag(tagKeys(numberedTags(1, 50))))
			requireNoError(t, untag([]string{"missing"}))
		})
	}
}

// TestRestoredOverLimitTags covers state saved before the limit was enforced.
func TestRestoredOverLimitTags(t *testing.T) {
	m := newMock()
	ctx := context.Background()

	data, err := json.Marshal(map[string]any{"streams": map[string]driver.StreamInfo{
		"cam": {StreamName: "cam", Version: "v1", Tags: numberedTags(1, 52)},
	}})
	requireNoError(t, err)
	requireNoError(t, m.Restore(ctx, snapshot.Segment{State: data}))

	ref := driver.StreamRef{StreamName: "cam"}
	requireException(t, m.TagStream(ctx, ref, map[string]string{"more": "v"}), "TagsPerResourceExceededLimitException")
	requireNoError(t, m.TagStream(ctx, ref, map[string]string{"k1": "new"}))
	requireNoError(t, m.UntagStream(ctx, ref, []string{"k1", "k2", "k3"}))
	requireNoError(t, m.TagStream(ctx, ref, map[string]string{"more": "v"}))
}
