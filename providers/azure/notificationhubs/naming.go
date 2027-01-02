package notificationhubs

import (
	"maps"
	"regexp"
	"strings"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/notification/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

// hubSep separates the namespace from the hub in a hub's topic name.
const hubSep = "/"

var namespaceNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{4,48}[A-Za-z0-9]$`)

func checkNamespaceName(name string) error {
	if !namespaceNamePattern.MatchString(name) {
		return errors.Newf(errors.InvalidArgument,
			"Namespace name '%s' is invalid. Names must be 6 to 50 characters long, contain only letters, "+
				"numbers and hyphens, start with a letter and end with a letter or number.", name)
	}

	return nil
}

// topicKey is the store key of a topic. Azure compares resource names without
// regard to case, and a namespace name is also a DNS label.
func topicKey(name string) string { return strings.ToLower(name) }

func (m *Mock) getTopic(name string) (*topicData, bool) {
	return m.topics.Get(topicKey(name))
}

// topicResourceID reads a topic's ARM id under the lifecycle lock.
func (m *Mock) topicResourceID(td *topicData) string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return td.info.ResourceID
}

// snapshotInfo copies the topic's info. The caller holds Mock.mu.
func (td *topicData) snapshotInfo() *driver.TopicInfo {
	info := td.info
	info.Tags = cloneTags(td.info.Tags)
	info.SubscriptionCount = td.subscriptions.Len()

	return &info
}

func cloneTags(tags map[string]string) map[string]string {
	if tags == nil {
		return map[string]string{}
	}

	return maps.Clone(tags)
}

// inScope reports whether a topic created in scope s is the one a request
// scoped to f means. Names compare as ARM compares them. An empty field on
// either side matches anything: a subscription-wide list has no resource group,
// and a topic created through the portable API has no scope at all.
func inScope(s, f scope.Scope) bool {
	same := func(a, b string) bool { return a == "" || b == "" || strings.EqualFold(a, b) }

	return same(s.Subscription, f.Subscription) && same(s.ResourceGroup, f.ResourceGroup)
}

func nameTaken(name string) error {
	return errors.Newf(errors.AlreadyExists,
		"Namespace name '%s' is not available. The specified name is already in use.", name)
}

// checkRegion rejects moving an existing topic to another region. "West US"
// and "westus" are the same region.
func checkRegion(info *driver.TopicInfo, region string) error {
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }

	if region == "" || info.Region == "" || norm(region) == norm(info.Region) {
		return nil
	}

	return errors.Newf(errors.FailedPrecondition,
		"The resource '%s' already exists in location '%s' in resource group '%s'. A resource with the same name "+
			"cannot be created in location '%s'. Please select a new resource name.",
		info.Name, info.Region, info.Scope.ResourceGroup, region)
}
