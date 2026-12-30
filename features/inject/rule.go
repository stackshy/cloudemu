package inject

import "github.com/stackshy/cloudemu/v2/config"

// Rule selects the driver calls an injected error replaces, by their labels.
// Service is the capability label ("storage") and Native the provider's own
// name for it ("s3", "gcs"); Operation is the driver method. An empty field
// matches any call.
type Rule struct {
	Cloud, Service, Native, Operation string
}

func (r Rule) matches(c *config.Call) bool {
	return c.Matches(r.Cloud, r.Service, r.Native, r.Operation)
}

// covers reports whether every field set in r equals the one of other.
func (r Rule) covers(other Rule) bool {
	return (r.Cloud == "" || r.Cloud == other.Cloud) && (r.Service == "" || r.Service == other.Service) &&
		(r.Native == "" || r.Native == other.Native) && (r.Operation == "" || r.Operation == other.Operation)
}
