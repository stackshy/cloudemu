package sqs

import (
	"context"
	"net/url"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/regionctx"
)

const awsHostSuffix = ".amazonaws.com"

// queueHost is the AWS host of a region's queue URLs, which queues are stored
// under.
func queueHost(region string) string {
	return "sqs." + region + awsHostSuffix
}

// storedURL returns the URL a queue is stored under. The SQS server hands out
// queue URLs on its own host, which name no region, so those are looked up in
// the region of the request.
func (m *Mock) storedURL(ctx context.Context, queueURL string) string {
	u, err := url.Parse(queueURL)
	if err != nil || u.Host == "" {
		return queueURL
	}

	host := u.Host
	if !strings.HasSuffix(host, awsHostSuffix) {
		host = queueHost(regionctx.RegionOr(ctx, m.opts.Region))
	}

	return "https://" + host + u.Path
}
