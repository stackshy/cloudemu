package scope

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func fakeKind() DataPlaneKind {
	return DataPlaneKind{
		Service:    "fake",
		HostSuffix: []string{".fake.net", ".fake.cn"},
		Header:     "X-Fake-Parent",
		Parse: func(host, header string) (string, bool) {
			if name, _, ok := strings.Cut(host, "."); ok {
				return name, true
			}

			return header, header != ""
		},
	}
}

func TestDataPlaneKindParent(t *testing.T) {
	named := func(key string) DataPlaneParent { return DataPlaneParent{Service: "fake", Key: key} }
	fallback := DataPlaneParent{Service: "fake", Default: true}

	tests := []struct {
		name, host, header string
		want               DataPlaneParent
	}{
		{name: "host", host: "one.fake.net", want: named("one")},
		{name: "host with port and capitals", host: "One.Fake.CN:4568", want: named("one")},
		{name: "host before header", host: "one.fake.net", header: "two", want: named("one")},
		{name: "header on a bare host", host: "127.0.0.1:4568", header: " two ", want: named("two")},
		{name: "bare host", host: "127.0.0.1:4568", want: fallback},
		{name: "IPv6 host", host: "[::1]:4568", want: fallback},
		{name: "host of another service", host: "one.other.net", want: fallback},
		{name: "suffix without a label", host: ".fake.net", want: fallback},
		{name: "no host", want: fallback},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			k := fakeKind()

			assert.Equal(t, tc.want, k.Parent(tc.host, tc.header))
		})
	}
}

func TestDataPlaneKindKeepCase(t *testing.T) {
	k := fakeKind()
	k.KeepCase = true

	assert.Equal(t, DataPlaneParent{Service: "fake", Key: "One"}, k.Parent("One.Fake.NET:4568", ""))
}

func TestWithDataPlaneKeepsTheRequest(t *testing.T) {
	parent := DataPlaneParent{Service: "fake", Key: "one", ID: "id-1"}
	ctx := WithDataPlane(WithSubscription(context.Background(), "sub-1"), parent)

	req, ok := FromContext(ctx)
	assert.True(t, ok)
	assert.Equal(t, parent, req.DataPlane)
	assert.Equal(t, "sub-1", req.Scope.Subscription)
}
