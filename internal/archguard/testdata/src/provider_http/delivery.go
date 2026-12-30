package providerhttp

import (
	"context"
	"net/http"          // want
	"net/http/httputil" // want
	"net/url"
)

func deliver(ctx context.Context, u *url.URL) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return err
	}

	_, _ = httputil.DumpRequest(req, false)

	return nil
}
