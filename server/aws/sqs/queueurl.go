package sqs

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/regionctx"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// localURL is a stored queue URL on the scheme and host the client used.
// Clients that send queue calls to the queue URL's own host, such as the AWS
// SDK for JavaScript, then stay on the emulator.
func localURL(r *http.Request, stored string) string {
	u, err := url.Parse(stored)
	if err != nil {
		return stored
	}

	u.Scheme = "http"
	if r.TLS != nil {
		u.Scheme = "https"
	}

	u.Host = r.Host

	return u.String()
}

// inRequestRegion reports whether the queue is in the region the request was
// signed for. An unsigned request names no region and sees every queue.
func inRequestRegion(r *http.Request, queue *mqdriver.QueueInfo) bool {
	region := regionctx.RegionOr(r.Context(), "")

	return region == "" || strings.HasPrefix(queue.ARN, "arn:aws:sqs:"+region+":")
}
