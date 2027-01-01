package aws

import (
	"net"
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/awsregions"
	ecrsrv "github.com/stackshy/cloudemu/v2/server/aws/ecr"
	"github.com/stackshy/cloudemu/v2/server/wire/awsquery"
	"github.com/stackshy/cloudemu/v2/server/wire/sigv4"
)

// otherEndpoint reports whether r is signed for one region and sent to the
// endpoint of another, which AWS refuses. Only a regional AWS host name such as
// dynamodb.eu-west-1.amazonaws.com names a region; localhost and the global
// endpoints name none. An ECR registry host is left to the signed region.
func otherEndpoint(r *http.Request) bool {
	signed := awsquery.CredentialScopeRegion(r.Header.Get("Authorization"))
	if signed == "" {
		signed = sigv4.Region(r)
	}

	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}

	rest, ok := strings.CutSuffix(strings.ToLower(host), ".amazonaws.com")
	if !ok || signed == "" || ecrsrv.RegistryHostRegion(r.Host) != "" {
		return false
	}

	region := rest[strings.LastIndex(rest, ".")+1:]

	return awsregions.Known(region) && region != signed
}
