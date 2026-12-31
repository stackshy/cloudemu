package aws_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/smithy-go/middleware"
	"github.com/fxamacker/cbor/v2"

	"github.com/stackshy/cloudemu/v2"
	awsserver "github.com/stackshy/cloudemu/v2/server/aws"
)

var updateRefusals = flag.Bool("update-refusals", false, "rewrite testdata/refusals from today's answers")

// answerLog answers SDK calls from h and keeps the last answer.
type answerLog struct {
	h    http.Handler
	last *httptest.ResponseRecorder
}

func (a *answerLog) RoundTrip(r *http.Request) (*http.Response, error) {
	in := r.Clone(r.Context())
	in.Host, in.RequestURI = r.URL.Host, r.URL.RequestURI()

	if in.Body == nil {
		in.Body = http.NoBody
	}

	a.last = httptest.NewRecorder()
	a.h.ServeHTTP(a.last, in)

	return a.last.Result(), nil
}

// refusal is one SDK call the API refuses.
type refusal struct {
	name string
	call func(ctx context.Context, cfg aws.Config) error
}

// rawRefusal sends form to service in the query protocol, for a request the SDK
// cannot build.
func rawRefusal(name, service string, form url.Values) refusal {
	return refusal{name, func(ctx context.Context, cfg aws.Config) error {
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://aws.test/", strings.NewReader(form.Encode()))
		if err != nil {
			return err
		}

		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=test/20240101/us-east-1/"+service+
			"/aws4_request, SignedHeaders=host, Signature=0")

		resp, err := cfg.HTTPClient.Do(r)
		if err != nil {
			return err
		}
		defer resp.Body.Close()

		if resp.StatusCode < http.StatusBadRequest {
			return nil
		}

		return errors.New(resp.Status)
	}}
}

// refusalConfig is the client configuration of the refusals. It sends a request
// the SDK itself would refuse, so the answer comes from the server.
func refusalConfig(t *testing.T, log *answerLog) aws.Config {
	cfg := sdkConfig(t, "http://aws.test")
	cfg.HTTPClient = &http.Client{Transport: log}
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }
	cfg.APIOptions = append(cfg.APIOptions, func(s *middleware.Stack) error {
		_, _ = s.Initialize.Remove("OperationInputValidation")

		return nil
	})

	return cfg
}

var requestIDs = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// answerText is the status, the error headers and the body of an answer. A CBOR
// body is shown as JSON.
func answerText(t *testing.T, r *httptest.ResponseRecorder) string {
	body := bytes.TrimSpace(r.Body.Bytes())

	if strings.Contains(r.Header().Get("Content-Type"), "cbor") {
		var v map[string]any
		if err := cbor.Unmarshal(body, &v); err != nil {
			t.Fatal(err)
		}

		body, _ = json.Marshal(v)
	}

	head := fmt.Sprintf("%d %s", r.Code, r.Header().Get("Content-Type"))

	for _, name := range []string{"X-Amzn-Errortype", "X-Amzn-Query-Error"} {
		if v := r.Header().Get(name); v != "" {
			head += "\n" + name + ": " + v
		}
	}

	return requestIDs.ReplaceAllString(head+"\n"+string(body), "<request id>")
}

// checkRefusals pins, byte for byte, what the AWS SDK gets for the requests of
// rows. The rules live in the providers, the answers stay the same.
func checkRefusals(t *testing.T, service string, rows []refusal) {
	t.Helper()

	log := &answerLog{h: awsserver.New(awsserver.DriversFrom(cloudemu.NewAWS()))}
	cfg := refusalConfig(t, log)

	var got bytes.Buffer

	for _, row := range rows {
		log.last = nil

		if err := row.call(t.Context(), cfg); err == nil || log.last == nil {
			t.Errorf("%s: err = %v, want a refusal of the server", row.name, err)
			continue
		}

		fmt.Fprintf(&got, "== %s\n%s\n", row.name, answerText(t, log.last))
	}

	golden := "testdata/refusals/" + service + ".golden"

	if *updateRefusals {
		if err := os.WriteFile(golden, got.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(got.Bytes(), want) {
		t.Errorf("the answers changed, compare %s with:\n%s", golden, got.String())
	}
}
