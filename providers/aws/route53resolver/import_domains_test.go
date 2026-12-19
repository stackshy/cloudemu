package route53resolver

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stackshy/cloudemu/v2/config"
	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

type importEnv struct {
	m  *Mock
	s3 *s3.Mock
	fc *config.FakeClock
	id string
}

func newImportEnv(t *testing.T, wireS3 bool, opts ...config.Option) *importEnv {
	t.Helper()

	fc := config.NewFakeClock(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	o := config.NewOptions(append([]config.Option{config.WithClock(fc), config.WithRegion("us-east-1")}, opts...)...)
	e := &importEnv{m: New(o), s3: s3.New(o), fc: fc}

	if wireS3 {
		e.m.SetObjectStore(e.s3)
	}

	ctx := context.Background()
	require.NoError(t, e.s3.CreateBucket(ctx, "b"))

	dl, err := e.m.CreateFirewallDomainList(ctx, "", "dl", nil)
	require.NoError(t, err)

	e.id = dl.ID

	return e
}

func (e *importEnv) put(t *testing.T, key, body string) {
	t.Helper()
	require.NoError(t, e.s3.PutObject(context.Background(), "b", key, []byte(body), "text/plain", nil))
}

func (e *importEnv) domains(t *testing.T) []string {
	t.Helper()

	got, _, err := e.m.ListFirewallDomains(context.Background(), e.id, driver.ListOptions{})
	require.NoError(t, err)

	return got
}

func TestImportFirewallDomainsReplaces(t *testing.T) {
	e := newImportEnv(t, true)
	ctx := context.Background()

	_, err := e.m.UpdateFirewallDomains(ctx, e.id, domainOpAdd, []string{"old.example.com"})
	require.NoError(t, err)

	e.put(t, "d.txt", "a.example.com\r\n\r\n*.b.example.com\na.example.com\nc.example.org.\n")

	out, err := e.m.ImportFirewallDomains(ctx, e.id, domainOpReplace, "s3://b/d.txt")
	require.NoError(t, err)
	assert.Equal(t, fwStatusComplete, out.Status)
	assert.Equal(t, []string{"a.example.com", "*.b.example.com", "c.example.org."}, e.domains(t))

	got, err := e.m.GetFirewallDomainList(ctx, e.id)
	require.NoError(t, err)
	assert.Equal(t, int32(3), got.DomainCount)
	assert.Equal(t, fwStatusComplete, got.Status)
	assert.Empty(t, got.StatusMessage)
}

func TestImportFirewallDomainsHTTPSURL(t *testing.T) {
	e := newImportEnv(t, true)
	e.put(t, "p/d.txt", "a.example.com\n")

	for _, u := range []string{
		"https://b.s3.us-east-1.amazonaws.com/p/d.txt",
		"https://s3.us-east-1.amazonaws.com/b/p/d.txt",
	} {
		out, err := e.m.ImportFirewallDomains(context.Background(), e.id, domainOpReplace, u)
		require.NoError(t, err)
		assert.Equal(t, fwStatusComplete, out.Status, u)
	}
}

func TestImportFirewallDomainsAsyncSettle(t *testing.T) {
	e := newImportEnv(t, true, config.WithAsyncSettle())
	ctx := context.Background()
	e.put(t, "d.txt", "a.example.com\n")

	out, err := e.m.ImportFirewallDomains(ctx, e.id, domainOpReplace, "s3://b/d.txt")
	require.NoError(t, err)
	assert.Equal(t, fwStatusImporting, out.Status)

	got, _ := e.m.GetFirewallDomainList(ctx, e.id)
	assert.Equal(t, fwStatusImporting, got.Status)

	_, err = e.m.ImportFirewallDomains(ctx, e.id, domainOpReplace, "s3://b/d.txt")
	assert.Error(t, err, "second import while IMPORTING conflicts")

	e.fc.Advance(settleDomainImport)

	got, _ = e.m.GetFirewallDomainList(ctx, e.id)
	assert.Equal(t, fwStatusComplete, got.Status)

	lists, _, _ := e.m.ListFirewallDomainLists(ctx, driver.ListOptions{})
	assert.Equal(t, fwStatusComplete, lists[0].Status)
}

func TestImportFirewallDomainsFileFailures(t *testing.T) {
	tooMany := "a.example.com\n"

	var sb strings.Builder
	for i := 0; i <= maxImportDomains; i++ {
		sb.WriteString("d")
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(".example.com\n")
	}

	tests := []struct {
		name  string
		wire  bool
		url   string
		body  string
		wants string
	}{
		{"unwired S3", false, "s3://b/d.txt", tooMany, "no S3 service"},
		{"missing bucket", true, "s3://nope/d.txt", tooMany, "cannot read"},
		{"missing key", true, "s3://b/nope.txt", tooMany, "cannot read"},
		{"invalid domain", true, "s3://b/d.txt", "ok.example.com\nbad_domain.com\n", "line 2"},
		{"too many domains", true, "s3://b/d.txt", sb.String(), "more than"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := newImportEnv(t, tc.wire)
			ctx := context.Background()
			e.put(t, "d.txt", tc.body)

			_, err := e.m.UpdateFirewallDomains(ctx, e.id, domainOpAdd, []string{"keep.example.com"})
			require.NoError(t, err)

			out, err := e.m.ImportFirewallDomains(ctx, e.id, domainOpReplace, tc.url)
			require.NoError(t, err)
			assert.Equal(t, fwStatusImportFailed, out.Status)
			assert.Contains(t, out.StatusMessage, tc.wants)
			assert.Equal(t, []string{"keep.example.com"}, e.domains(t))

			got, _ := e.m.GetFirewallDomainList(ctx, e.id)
			assert.Equal(t, fwStatusImportFailed, got.Status)
			assert.Equal(t, int32(1), got.DomainCount)
		})
	}
}

func TestImportFirewallDomainsRequestErrors(t *testing.T) {
	e := newImportEnv(t, true)
	ctx := context.Background()

	_, err := e.m.ImportFirewallDomains(ctx, e.id, "ADD", "s3://b/d.txt")
	require.Error(t, err)
	assert.True(t, cerrors.IsInvalidArgument(err))

	for _, u := range []string{"", "ftp://b/k", "s3://b", "not a url", "https://example.com/b/k"} {
		_, err = e.m.ImportFirewallDomains(ctx, e.id, domainOpReplace, u)
		require.Error(t, err, u)
		assert.True(t, cerrors.IsInvalidArgument(err), u)
	}

	_, err = e.m.ImportFirewallDomains(ctx, "missing", domainOpReplace, "s3://b/d.txt")
	assert.True(t, cerrors.IsNotFound(err))
}

func TestValidFirewallDomain(t *testing.T) {
	long := strings.Repeat("a", 64) + ".com"
	tests := map[string]bool{
		"example.com": true, "*.example.com": true, "a-b.example.com.": true, "EXAMPLE.COM": true,
		"localhost": true, "": false, "*": false, "*example.com": false, "a.*.com": false,
		"a..com": false, "-a_b.com": false, "bad_domain.com": false, "a b.com": false,
		long: false, strings.Repeat("a.", 128) + "a": false, ".": false,
	}

	for d, want := range tests {
		assert.Equal(t, want, validFirewallDomain(d), d)
	}
}
