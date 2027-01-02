package eks

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	eksdriver "github.com/stackshy/cloudemu/v2/services/eks/driver"
)

// arnKind identifies which EKS store an ARN points at.
type arnKind int

const (
	arnCluster arnKind = iota
	arnNodegroup
	arnFargate
	arnAddon
	arnAccessEntry
)

// arnParts is the number of colon-separated fields in a full EKS ARN
// (arn:aws:eks:<region>:<account>:<resource-path>); the resource path is the
// sixth field and itself may contain slashes.
const arnParts = 6

// arnEKS is the service field of an EKS ARN.
const arnEKS = "eks"

// The positions of the service, region and account fields of an ARN.
const (
	arnService      = 2
	arnRegionField  = 3
	arnAccountField = 4
)

// childSegs is the minimum slash-separated segment count for a child-resource
// ARN path (<kind>/<cluster>/<name>[/<uuid>]); clusterSegs is the minimum for a
// cluster ARN path (cluster/<name>).
const (
	childSegs   = 3
	clusterSegs = 2
)

// parseResourceRef resolves an EKS resource ARN to the store it lives in and
// the key that store is indexed by. Real EKS tags every resource type
// (cluster, nodegroup, Fargate profile, add-on); the resource path segment
// selects the kind:
//
//	cluster/<name>
//	nodegroup/<cluster>/<name>[/<uuid>]
//	fargateprofile/<cluster>/<name>[/<uuid>]
//	addon/<cluster>/<name>[/<uuid>]
//	access-entry/<cluster>/<role|user>/<account>/<name>/<uuid>
//
// A value that is not an ARN is a resource path or a bare cluster name, so
// direct programmatic callers keep working. An ARN has to be an EKS one, and
// one that names none of these paths is not found.
func parseResourceRef(arn string) (kind arnKind, key string, err error) {
	path, isARN := arn, strings.HasPrefix(arn, "arn:")

	if isARN {
		fields := strings.SplitN(arn, ":", arnParts)
		if len(fields) != arnParts || fields[arnService] != arnEKS {
			return arnCluster, "", cerrors.NewReasonf(cerrors.InvalidArgument, eksdriver.ReasonBadRequest, "Invalid ARN: %s", arn)
		}

		path = fields[arnParts-1]
	}

	if kind, key, ok := parseResourcePath(arn, path); ok {
		return kind, key, nil
	}

	if isARN {
		return arnCluster, "", errNoResource(arn)
	}

	return arnCluster, path, nil
}

// parseResourcePath reads the <kind>/<cluster>[/<name>...] part of an ARN.
func parseResourcePath(arn, path string) (kind arnKind, key string, ok bool) {
	segs := strings.Split(path, "/")

	switch segs[0] {
	case "nodegroup":
		if len(segs) >= childSegs {
			return arnNodegroup, nodegroupKey(segs[1], segs[2]), true
		}
	case "fargateprofile":
		if len(segs) >= childSegs {
			return arnFargate, fargateKey(segs[1], segs[2]), true
		}
	case "addon":
		if len(segs) >= childSegs {
			return arnAddon, addonKey(segs[1], segs[2]), true
		}
	case "access-entry":
		// Access entries are looked up by their full ARN.
		return arnAccessEntry, arn, true
	case "cluster":
		if len(segs) == clusterSegs {
			return arnCluster, segs[1], true
		}
	}

	return arnCluster, "", false
}

func errNoResource(arn string) error {
	return cerrors.Newf(cerrors.NotFound, "resource %q not found", arn)
}

// checkOwner refuses an ARN of another account or region than the resource
// stored under the same name, whose ARN is stored.
func checkOwner(arn, stored string) error {
	want := strings.SplitN(stored, ":", arnParts)
	got := strings.SplitN(arn, ":", arnParts)

	if len(got) != arnParts || len(want) != arnParts {
		return nil
	}

	if got[arnRegionField] != want[arnRegionField] || got[arnAccountField] != want[arnAccountField] {
		return cerrors.NewReasonf(cerrors.NotFound, eksdriver.ReasonNotFound, "resource %q not found", arn)
	}

	return nil
}

// resourceTags returns a copy of the tags on the resource the ARN identifies
// and a setter that writes an updated tag map back. NotFound is returned when
// the resource does not exist. Callers hold m.mu.
func (m *Mock) resourceTags(arn string) (tags map[string]string, set func(map[string]string), err error) {
	kind, key, err := parseResourceRef(arn)
	if err != nil {
		return nil, nil, err
	}

	stored, tags, set, ok := m.taggedResource(kind, key)
	if !ok {
		return nil, nil, errNoResource(arn)
	}

	if err := checkOwner(arn, stored); err != nil {
		return nil, nil, err
	}

	return tags, set, nil
}

// taggedResource returns the ARN, the tags and the tag setter of the resource
// of kind stored under key.
func (m *Mock) taggedResource(kind arnKind, key string) (arn string, tags map[string]string, set func(map[string]string), ok bool) {
	switch kind {
	case arnNodegroup:
		ng, ok := m.nodegroups.Get(key)

		return ng.ARN, ng.Tags, func(t map[string]string) { ng.Tags = t; m.nodegroups.Set(key, ng) }, ok
	case arnFargate:
		fp, ok := m.fargateProfiles.Get(key)

		return fp.ARN, fp.Tags, func(t map[string]string) { fp.Tags = t; m.fargateProfiles.Set(key, fp) }, ok
	case arnAddon:
		ad, ok := m.addons.Get(key)

		return ad.ARN, ad.Tags, func(t map[string]string) { ad.Tags = t; m.addons.Set(key, ad) }, ok
	case arnAccessEntry:
		return m.accessEntryTags(key)
	case arnCluster:
	}

	c, ok := m.clusters.Get(key)

	return c.ARN, c.Tags, func(t map[string]string) { c.Tags = t; m.clusters.Set(key, c) }, ok
}

// TagResource adds or overwrites tags on any EKS resource identified by ARN
// (cluster, nodegroup, Fargate profile, or add-on).
func (m *Mock) TagResource(_ context.Context, arn string, tags map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, set, err := m.resourceTags(arn)
	if err != nil {
		return err
	}

	merged := copyTags(cur)
	if merged == nil {
		merged = make(map[string]string, len(tags))
	}

	for k, v := range tags {
		merged[k] = v
	}

	set(merged)

	return nil
}

// UntagResource removes tags by key from any EKS resource identified by ARN.
func (m *Mock) UntagResource(_ context.Context, arn string, keys []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	cur, set, err := m.resourceTags(arn)
	if err != nil {
		return err
	}

	merged := copyTags(cur)
	for _, k := range keys {
		delete(merged, k)
	}

	set(merged)

	return nil
}

// ListResourceTags returns the tags on any EKS resource identified by ARN.
func (m *Mock) ListResourceTags(_ context.Context, arn string) (map[string]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cur, _, err := m.resourceTags(arn)
	if err != nil {
		return nil, err
	}

	out := make(map[string]string, len(cur))
	for k, v := range cur {
		out[k] = v
	}

	return out, nil
}

// accessEntryTags finds an access entry by ARN for the tagging calls.
// Callers hold m.mu.
func (m *Mock) accessEntryTags(arn string) (stored string, tags map[string]string, set func(map[string]string), ok bool) {
	//nolint:gocritic // Store.All copies values out anyway; the per-iter copy here is no extra cost.
	for key, e := range m.accessEntries.All() {
		if e.ARN == arn {
			return e.ARN, e.Tags, func(t map[string]string) { e.Tags = t; m.accessEntries.Set(key, e) }, true
		}
	}

	return "", nil, nil, false
}
