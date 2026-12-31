package bigquery

import (
	"net/http"
	"net/url"
	"strconv"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

const (
	maxResultsBits = 32 // maxResults is a uint32

	// listEtag is the fixed etag of every list page.
	listEtag = "cloudemu"
)

func writeInvalidValue(w http.ResponseWriter, field, value string) {
	gcprest.WriteCErr(w, cerrors.Newf(cerrors.InvalidArgument, "Invalid value for %s: %s is not a valid value", field, value))
}

// pageOptions decodes the paging parameters of a list. On one that is not of
// its type it writes a 400 and returns ok=false.
func pageOptions(w http.ResponseWriter, q url.Values) (opts driver.PageOptions, ok bool) {
	opts.PageToken = q.Get("pageToken")

	if raw := q.Get("maxResults"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, maxResultsBits)
		if err != nil {
			writeInvalidValue(w, "maxResults", raw)
			return driver.PageOptions{}, false
		}

		opts.MaxResults = uint32(n)
	}

	return opts, true
}

// datasetListOptions decodes the parameters of datasets.list as pageOptions does.
func datasetListOptions(w http.ResponseWriter, q url.Values) (opts driver.DatasetListOptions, ok bool) {
	opts.Filter = q.Get("filter")

	if raw := q.Get("all"); raw != "" {
		all, err := strconv.ParseBool(raw)
		if err != nil {
			writeInvalidValue(w, "all", raw)
			return driver.DatasetListOptions{}, false
		}

		opts.All = all
	}

	opts.PageOptions, ok = pageOptions(w, q)

	return opts, ok
}
