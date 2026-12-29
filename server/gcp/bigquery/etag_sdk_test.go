package bigquery_test

import (
	"errors"
	"net/http"
	"testing"

	bq "google.golang.org/api/bigquery/v2"
	"google.golang.org/api/googleapi"
)

// etagCall sends one edit with an If-Match header and a body etag, either of
// which may be empty, and returns the new etag.
type etagCall func(ifMatch, bodyEtag string) (string, error)

func setIfMatch(h http.Header, etag string) {
	if etag != "" {
		h.Set("If-Match", etag)
	}
}

func etagOf(res interface{ etag() string }, err error) (string, error) {
	if err != nil {
		return "", err
	}

	return res.etag(), nil
}

type (
	sdkDataset bq.Dataset
	sdkTable   bq.Table
)

func (d *sdkDataset) etag() string { return d.Etag }
func (t *sdkTable) etag() string   { return t.Etag }

// TestSDKEtagPrecondition: the Go and Python clients send the etag they read in
// If-Match, and a stale one is refused with 412 conditionNotMet.
func TestSDKEtagPrecondition(t *testing.T) {
	svc := newSDK(t)

	if _, err := svc.Datasets.Insert(sdkProject, &bq.Dataset{
		DatasetReference: &bq.DatasetReference{DatasetId: "ds"},
	}).Do(); err != nil {
		t.Fatalf("Datasets.Insert: %v", err)
	}

	if _, err := svc.Tables.Insert(sdkProject, "ds", &bq.Table{
		TableReference: &bq.TableReference{ProjectId: sdkProject, DatasetId: "ds", TableId: "t"},
	}).Do(); err != nil {
		t.Fatalf("Tables.Insert: %v", err)
	}

	for name, call := range map[string]etagCall{
		"datasets.patch": func(ifMatch, body string) (string, error) {
			c := svc.Datasets.Patch(sdkProject, "ds", &bq.Dataset{Description: "d", Etag: body})
			setIfMatch(c.Header(), ifMatch)
			ds, err := c.Do()

			return etagOf((*sdkDataset)(ds), err)
		},
		"datasets.update": func(ifMatch, body string) (string, error) {
			c := svc.Datasets.Update(sdkProject, "ds", &bq.Dataset{Description: "d", Etag: body})
			setIfMatch(c.Header(), ifMatch)
			ds, err := c.Do()

			return etagOf((*sdkDataset)(ds), err)
		},
		"tables.patch": func(ifMatch, body string) (string, error) {
			c := svc.Tables.Patch(sdkProject, "ds", "t", &bq.Table{Description: "d", Etag: body})
			setIfMatch(c.Header(), ifMatch)
			tbl, err := c.Do()

			return etagOf((*sdkTable)(tbl), err)
		},
		"tables.update": func(ifMatch, body string) (string, error) {
			c := svc.Tables.Update(sdkProject, "ds", "t", &bq.Table{Description: "d", Etag: body})
			setIfMatch(c.Header(), ifMatch)
			tbl, err := c.Do()

			return etagOf((*sdkTable)(tbl), err)
		},
	} {
		t.Run(name, func(t *testing.T) { checkEtagPrecondition(t, call) })
	}
}

func checkEtagPrecondition(t *testing.T, call etagCall) {
	t.Helper()

	first, err := call("", "")
	if err != nil {
		t.Fatalf("no etag: %v", err)
	}

	second, err := call(first, "")
	if err != nil {
		t.Fatalf("matching If-Match: %v", err)
	}

	third, err := call(`"`+second+`"`, "")
	if err != nil {
		t.Fatalf("matching quoted If-Match: %v", err)
	}

	if _, err = call("", third); err != nil {
		t.Fatalf("matching etag in the body: %v", err)
	}

	if _, err = call("*", first); err != nil {
		t.Fatalf("If-Match *: %v", err)
	}

	for name, sent := range map[string][2]string{"If-Match": {first, ""}, "body": {"", first}} {
		_, err = call(sent[0], sent[1])

		var ge *googleapi.Error
		if !errors.As(err, &ge) {
			t.Fatalf("stale etag in %s: %v, want a googleapi.Error", name, err)
		}

		if ge.Code != http.StatusPreconditionFailed || len(ge.Errors) == 0 || ge.Errors[0].Reason != "conditionNotMet" {
			t.Fatalf("stale etag in %s: %v, want 412 conditionNotMet", name, err)
		}
	}
}
