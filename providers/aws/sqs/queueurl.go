package sqs

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

const awsHostSuffix = ".amazonaws.com"

// queueHost is the AWS host of a region's queue URLs, which queues are stored
// under.
func queueHost(region string) string {
	return "sqs." + region + awsHostSuffix
}

// storedURL returns the URL a queue is stored under. The SQS server hands out
// queue URLs on its own host, which name no region, so those are looked up in
// the region of the provider.
func (m *Mock) storedURL(queueURL string) string {
	host, account, name, ok := driver.SplitQueueURL(queueURL)
	if !ok {
		return queueURL
	}

	if !strings.HasSuffix(host, awsHostSuffix) {
		host = queueHost(m.opts.Region)
	}

	return "https://" + host + "/" + account + "/" + name
}
