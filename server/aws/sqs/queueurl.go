package sqs

import (
	"net/http"
	"net/url"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// localURL is a stored queue URL on the scheme and host the client used.
// Clients that send queue calls to the queue URL's own host, such as the AWS
// SDK for JavaScript, then stay on the emulator.
//
// Unlike an AWS queue URL, it names no region. It stands for the queue in the
// region each request is signed for, or the default region if none is.
func localURL(r *http.Request, stored string) string {
	u, err := url.Parse(stored)
	if err != nil {
		return stored
	}

	u.Scheme = wire.RequestScheme(r)
	u.Host = r.Host

	return u.String()
}
