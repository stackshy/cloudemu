package sqs

import (
	"net/http"
	"net/url"
	"strings"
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

	u.Scheme = requestScheme(r)
	u.Host = r.Host

	return u.String()
}

// requestScheme is the scheme the client used. Behind a proxy that terminates
// TLS the request reaches the emulator over plain HTTP, so the proxy's first
// X-Forwarded-Proto value wins when it names http or https.
func requestScheme(r *http.Request) string {
	forwarded, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	if proto := strings.ToLower(strings.TrimSpace(forwarded)); proto == "http" || proto == "https" {
		return proto
	}

	if r.TLS != nil {
		return "https"
	}

	return "http"
}
