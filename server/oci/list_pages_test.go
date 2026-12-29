package oci_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/servetest/listpages"
	ociprovider "github.com/stackshy/cloudemu/v2/providers/oci"
	ociserver "github.com/stackshy/cloudemu/v2/server/oci"
)

// TestListPagesContinueAfterTheLastItem deletes the bucket of each page before
// it asks for the next one: no bucket is skipped.
func TestListPagesContinueAfterTheLastItem(t *testing.T) {
	cloud := ociprovider.New()

	ts := httptest.NewServer(ociserver.New(ociserver.DriversFrom(cloud)))
	t.Cleanup(ts.Close)

	var ns string

	answer, _ := listpages.Call(t, http.MethodGet, ts.URL+"/n", "")
	if err := json.Unmarshal(answer, &ns); err != nil {
		t.Fatal(err)
	}

	buckets := ts.URL + "/n/" + ns + "/b"
	names := []string{"bucket-a", "bucket-b", "bucket-c"}

	for _, n := range names {
		listpages.Call(t, http.MethodPost, buckets, fmt.Sprintf(`{"name":%q,"compartmentId":%q}`, n, config.DefaultTenancyOCID))
	}

	listpages.Check(t, listpages.List{
		Want: names,
		Page: func(token string) ([]string, string) {
			body, header := listpages.Call(t, http.MethodGet,
				buckets+"?limit=1&compartmentId="+config.DefaultTenancyOCID+"&page="+url.QueryEscape(token), "")
			items, _ := listpages.Items(t, []byte(`{"items":`+string(body)+`}`), "items", "name", "")

			return items, header.Get("Opc-Next-Page")
		},
		Delete: func(n string) { listpages.Call(t, http.MethodDelete, buckets+"/"+n, "") },
	})
}
