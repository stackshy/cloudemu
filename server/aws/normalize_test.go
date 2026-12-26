package aws

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cloudemu "github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/server"
)

func formPost(target, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	r.Header.Set("Content-Type", urlEncodedForm)

	return r
}

func TestQueryFormNormalizerRestoresBody(t *testing.T) {
	const body = "Action=CreateUser&UserName=u1&Version=2010-05-08"

	r := formPost("/?Extra=1&Action=FromQuery", body)

	got := NormalizeQueryForm(r)
	if got == r {
		t.Fatal("NormalizeQueryForm returned the request unchanged")
	}

	if err := QueryFormError(got); err != nil {
		t.Fatalf("QueryFormError = %v", err)
	}

	if a := got.Form["Action"]; len(a) != 2 || a[0] != "CreateUser" || a[1] != "FromQuery" {
		t.Errorf("Form[Action] = %q, want the body value, then the URL's", a)
	}

	if got.PostForm.Get("UserName") != "u1" || got.PostForm.Get("Extra") != "" {
		t.Errorf("PostForm = %v, want the body values only", got.PostForm)
	}

	if r.Form != nil {
		t.Error("NormalizeQueryForm changed the caller's request")
	}

	read, err := io.ReadAll(got.Body)
	if err != nil || string(read) != body {
		t.Errorf("body after normalizing = %q, %v; want it whole", read, err)
	}
}

// A call with its Action in the URL (a presigned call, an SNS SubscribeURL)
// gets the URL values as its form.
func TestQueryFormNormalizerReadsURLCalls(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/?Action=DescribeRegions&Version=2016-11-15", nil)

	got := NormalizeQueryForm(r)
	if got.Form.Get("Action") != "DescribeRegions" || got.Form.Get("Version") != "2016-11-15" {
		t.Errorf("Form = %v, want the URL values", got.Form)
	}

	if r.Form != nil {
		t.Error("NormalizeQueryForm changed the caller's request")
	}
}

func TestQueryFormNormalizerSkipsOtherRequests(t *testing.T) {
	json := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	json.Header.Set("Content-Type", "application/x-amz-json-1.1")

	target := formPost("/", "Action=x")
	target.Header.Set("X-Amz-Target", "AmazonSQS.ListQueues")

	for name, r := range map[string]*http.Request{
		"get":          httptest.NewRequest(http.MethodGet, "/bucket?prefix=x", nil),
		"json":         json,
		"x-amz-target": target,
	} {
		if got := NormalizeQueryForm(r); got != r {
			t.Errorf("%s: NormalizeQueryForm rewrote a request that is not a query form", name)
		}
	}
}

// An oversized form is never parsed and never falls through unrouted: the
// error is recorded, no route claims the request, and the server answers it
// with a query error.
func TestQueryFormOversized(t *testing.T) {
	body := "Action=CreateDBInstance&Pad=" + strings.Repeat("a", queryFormLimit)

	srv := NewFromProvider(cloudemu.NewAWS())

	got, _, h := srv.Resolve(formPost("/", body))

	if err := QueryFormError(got); !errors.Is(err, server.ErrBodyTooLarge) {
		t.Fatalf("QueryFormError = %v, want ErrBodyTooLarge", err)
	}

	if got.Form != nil || got.PostForm != nil {
		t.Error("an oversized form was parsed")
	}

	if h != nil {
		t.Fatalf("oversized form routed to %T, want no handler", h)
	}

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, formPost("/", body))

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "<Error>") {
		t.Errorf("answer = %d %s, want a 400 query error", rec.Code, rec.Body.String())
	}
}

func TestQueryFormMalformed(t *testing.T) {
	got := NormalizeQueryForm(formPost("/", "Action=%zz"))

	if QueryFormError(got) == nil || got.Form != nil {
		t.Errorf("malformed form: error %v, form %v; want an error and no form", QueryFormError(got), got.Form)
	}
}
