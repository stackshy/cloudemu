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

// SplitQueueURL returns the parts of a queue URL, scheme://host/account/name.
// Any other shape is not a queue URL, including one with a query or fragment.
func SplitQueueURL(queueURL string) (host, account, name string, ok bool) {
	u, err := url.Parse(queueURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", "", "", false
	}

	account, name, ok = strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	if !ok || account == "" || name == "" || strings.Contains(name, "/") {
		return "", "", "", false
	}

	return u.Host, account, name, true
}

// storedURL returns the URL a queue is stored under. The SQS server hands out
// queue URLs on its own host, which name no region, so those are looked up in
// the region of the request.
func (m *Mock) storedURL(ctx context.Context, queueURL string) string {
	host, account, name, ok := SplitQueueURL(queueURL)
	if !ok {
		return queueURL
	}

	if !strings.HasSuffix(host, awsHostSuffix) {
		host = queueHost(regionctx.RegionOr(ctx, m.opts.Region))
	}

	return "https://" + host + "/" + account + "/" + name
}
