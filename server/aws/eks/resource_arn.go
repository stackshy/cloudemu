package eks

import (
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/awsauthz"
)

// The resource types of EKS ARNs (Service Authorization Reference, Amazon
// EKS, "Resource types").
const (
	arnKindCluster     = "cluster"
	arnKindNodegroup   = "nodegroup"
	arnKindFargate     = "fargateprofile"
	arnKindAddon       = "addon"
	arnKindAccessEntry = "access-entry"
)

// tagRef is what a tagging ARN names: an EKS ARN
// arn:<partition>:eks:<region>:<account>:<kind>/<cluster>[/<name>...].
type tagRef struct {
	region, account, kind string
	// cluster and name are the cluster and child resource names; name is
	// empty for a cluster or an access entry.
	cluster, name string
}

// The fields of an ARN: arn:partition:service:region:account:resource.
const (
	arnFields = 6

	arnFieldService  = 2
	arnFieldRegion   = 3
	arnFieldAccount  = 4
	arnFieldResource = 5
)

// parseARNFields splits an ARN. ok is false when the value is not shaped like
// one.
func parseARNFields(arn string) (fields []string, ok bool) {
	fields = strings.SplitN(arn, ":", arnFields)

	return fields, len(fields) == arnFields && fields[0] == "arn"
}

// parseTagARN reads a tagging ARN the way the provider resolves it: a
// cluster by cluster/<name>, a nodegroup, Fargate profile or add-on by
// <kind>/<cluster>/<name> (a trailing id is ignored), and an access entry by
// its whole ARN. ok is false for any other value.
func parseTagARN(arn string) (tagRef, bool) {
	fields, ok := parseARNFields(arn)
	if !ok || fields[arnFieldService] != signingName {
		return tagRef{}, false
	}

	ref, ok := parseResourcePath(strings.Split(fields[arnFieldResource], "/"))
	ref.region, ref.account = fields[arnFieldRegion], fields[arnFieldAccount]

	return ref, ok
}

// parseResourcePath reads the <kind>/<cluster>[/<name>...] part of an EKS ARN.
func parseResourcePath(segs []string) (tagRef, bool) {
	const (
		clusterSegs = 2
		childSegs   = 3
	)

	if len(segs) < clusterSegs {
		return tagRef{}, false
	}

	ref := tagRef{kind: segs[0], cluster: segs[1]}

	switch ref.kind {
	case arnKindCluster:
		return ref, len(segs) == clusterSegs
	case arnKindNodegroup, arnKindFargate, arnKindAddon:
		if len(segs) < childSegs {
			return tagRef{}, false
		}

		ref.name = segs[2]

		return ref, true
	case arnKindAccessEntry:
		return ref, len(segs) > clusterSegs
	default:
		return tagRef{}, false
	}
}

// resource is the ARN a tagging call on arn is authorized on. It is rebuilt
// from the names the provider resolves the resource by, so a trailing id or
// another partition cannot slip past a policy. An access entry is looked up
// by its whole ARN, and a value that names no resource is checked as given.
func (t *tagRef) resource(s awsauthz.Scope, arn string) string {
	s.Region, s.AccountID = t.region, t.account

	switch t.kind {
	case arnKindCluster:
		return s.ARN(signingName, t.kind+"/"+t.cluster)
	case arnKindNodegroup, arnKindFargate, arnKindAddon:
		return s.ARN(signingName, t.kind+"/"+t.cluster+"/"+t.name)
	default:
		return arn
	}
}
