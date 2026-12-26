package aws

import (
	"context"
	"net/http"
	"net/url"

	"github.com/stackshy/cloudemu/v2/server"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
)

// queryFormLimit is the largest form body the query normalizer reads. It is
// CloudFormation's, the largest any query handler accepts (templates go in
// the form).
const queryFormLimit = 8 << 20

// queryFormErrorKey keys the form error NormalizeQueryForm records.
type queryFormErrorKey struct{}

// NormalizeQueryForm parses the form of an AWS query request once, before
// routing: a POST with a form content type and no X-Amz-Target. It reads a
// buffered copy of the body, fills Form and PostForm on the request it
// returns and leaves the body readable from the first byte, so query routes
// read Action and Version from the form while the handler, and the SigV4
// hash, read the body again. A body over the limit, or a form or query
// string that does not parse, leaves the form unset and is recorded for
// QueryFormError, so the request is answered with that error instead of
// being routed as if it named no action. A compressed form is left to the
// service that decompresses it.
//
// A call with its Action in the URL (a presigned call, an SNS SubscribeURL)
// gets the URL values as its Form; its body, if any, is not read.
func NormalizeQueryForm(r *http.Request) *http.Request {
	if !awsquery.IsFormPost(r) {
		return normalizeQueryURL(r)
	}

	if r.PostForm != nil || r.Header.Get("Content-Encoding") != "" {
		return r
	}

	post, query, err := readQueryForm(r)
	if err != nil {
		return r.WithContext(context.WithValue(r.Context(), queryFormErrorKey{}, err))
	}

	// Form holds the body values first, then the URL's, as ParseForm builds it.
	form := make(url.Values, len(post)+len(query))

	for _, vs := range []url.Values{post, query} {
		for k, v := range vs {
			form[k] = append(form[k], v...)
		}
	}

	out := r.WithContext(r.Context())
	out.PostForm, out.Form = post, form

	return out
}

// normalizeQueryURL fills Form from the URL of a query call that carries its
// parameters there.
func normalizeQueryURL(r *http.Request) *http.Request {
	if r.Form != nil || r.Header.Get("X-Amz-Target") != "" || r.URL.Query().Get("Action") == "" {
		return r
	}

	out := r.WithContext(r.Context())
	out.Form = r.URL.Query()

	return out
}

// readQueryForm returns the body and URL values of r, leaving the body
// readable again.
func readQueryForm(r *http.Request) (post, query url.Values, err error) {
	body, err := server.PeekBody(r, queryFormLimit)
	if err != nil {
		return nil, nil, err
	}

	if post, err = url.ParseQuery(string(body)); err != nil {
		return nil, nil, err
	}

	if query, err = url.ParseQuery(r.URL.RawQuery); err != nil {
		return nil, nil, err
	}

	return post, query, nil
}

// QueryFormError returns the error NormalizeQueryForm met reading the form
// of r, or nil.
func QueryFormError(r *http.Request) error {
	err, _ := r.Context().Value(queryFormErrorKey{}).(error)

	return err
}
