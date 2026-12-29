package loadbalancer

import (
	"context"
	"strings"

	"github.com/stackshy/cloudemu/v2/internal/computeop"
	"github.com/stackshy/cloudemu/v2/internal/idgen"
	"github.com/stackshy/cloudemu/v2/services/loadbalancer/driver"
	opdriver "github.com/stackshy/cloudemu/v2/services/operations/driver"
)

func (m *Mock) operation(ctx context.Context, c computeop.Change) (opdriver.Start, bool) { //nolint:gocritic // passed on as is
	return computeop.Describe(ctx, m.opts.Clock.Now(), c)
}

// arnName is the name in a forwarding rule or backend service ARN,
// "projects/p/forwardingRules/name".
func arnName(arn string) string {
	const parts = 4

	s := strings.SplitN(arn, "/", parts)

	return s[len(s)-1]
}

// scopedName splits the driver name of a regional rule or backend service,
// "region\x00name". A global one is the plain name.
func scopedName(driverName string) (scope, name string) {
	if location, rest, ok := strings.Cut(driverName, keySep); ok {
		return computeop.ScopeOf(location), rest
	}

	return computeop.ScopeGlobal, driverName
}

func (m *Mock) ruleOperation(ctx context.Context, driverName, id, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Project: m.project(ctx), Collection: collForwardingRules, Type: opType}
	c.Scope, c.Name = scopedName(driverName)

	if id != "" {
		c.TargetID = idgen.GCPNumericID(id)
	}

	return m.operation(ctx, c)
}

func (m *Mock) backendServiceOperation(ctx context.Context, driverName, opType string) (opdriver.Start, bool) {
	c := computeop.Change{Project: m.project(ctx), Collection: collBackendServices, Type: opType}
	c.Scope, c.Name = scopedName(driverName)

	return m.operation(ctx, c)
}

func (m *Mock) resourceOperation(ctx context.Context, collection, location, name, opType string) (opdriver.Start, bool) {
	c := computeop.Change{
		Project: m.project(ctx), Scope: computeop.ScopeOf(location), Collection: collection, Name: name, Type: opType,
	}

	if res, ok := m.gcpResources.Get(m.resourceKey(ctx, collection, location, name)); ok {
		c.TargetID = res.ID
	}

	return m.operation(ctx, c)
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) createLoadBalancerOperation(ctx context.Context, _ driver.LBConfig, out *driver.LBInfo) (opdriver.Start, bool) {
	return m.ruleOperation(ctx, out.Name, out.ID, "insert")
}

func (m *Mock) deleteLoadBalancerOperation(ctx context.Context, arn string) (opdriver.Start, bool) {
	return m.ruleOperation(ctx, arnName(arn), "", "delete")
}

func (m *Mock) patchGCPForwardingRuleOperation(ctx context.Context, name string, _ func(*driver.LBInfo) error) (opdriver.Start, bool) {
	return m.ruleOperation(ctx, name, "", "patch")
}

//nolint:gocritic // hugeParam: a describe function takes the parameters of its method.
func (m *Mock) createTargetGroupOperation(
	ctx context.Context, _ driver.TargetGroupConfig, out *driver.TargetGroupInfo,
) (opdriver.Start, bool) {
	return m.backendServiceOperation(ctx, out.Name, "insert")
}

func (m *Mock) deleteTargetGroupOperation(ctx context.Context, arn string) (opdriver.Start, bool) {
	return m.backendServiceOperation(ctx, arnName(arn), "delete")
}

func (m *Mock) patchGCPBackendServiceOperation(ctx context.Context, name string, _ func(*driver.TargetGroupInfo)) (opdriver.Start, bool) {
	return m.backendServiceOperation(ctx, name, "patch")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) putGCPResourceOperation(ctx context.Context, res driver.GCPResource) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, res.Collection, res.Scope, res.Name, "insert")
}

func (m *Mock) updateGCPResourceOperation(
	ctx context.Context, collection string, scope string, name string, _ func(*driver.GCPResource),
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collection, scope, name, "patch")
}

func (m *Mock) deleteGCPResourceOperation(ctx context.Context, collection, scope, name string) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collection, scope, name, "delete")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) insertGCPBackendBucketOperation(ctx context.Context, res driver.GCPResource) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, driver.GCPBackendBucketCollection, backendBucketScope, res.Name, "insert")
}

func (m *Mock) updateGCPBackendBucketOperation(
	ctx context.Context, name string, _ func(*driver.GCPResource) error,
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, driver.GCPBackendBucketCollection, backendBucketScope, name, "patch")
}

func (m *Mock) deleteGCPBackendBucketOperation(ctx context.Context, name string) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, driver.GCPBackendBucketCollection, backendBucketScope, name, "delete")
}

//nolint:gocritic // the signature of the method it describes
func (m *Mock) insertGCPServiceAttachmentOperation(ctx context.Context, res driver.GCPResource) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, driver.GCPServiceAttachmentCollection, res.Scope, res.Name, "insert")
}

func (m *Mock) updateGCPServiceAttachmentOperation(
	ctx context.Context, region string, name string, _ func(*driver.GCPResource) error,
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, driver.GCPServiceAttachmentCollection, region, name, "patch")
}

func (m *Mock) deleteGCPServiceAttachmentOperation(ctx context.Context, region, name string) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, driver.GCPServiceAttachmentCollection, region, name, "delete")
}

func (m *Mock) attachGCPNetworkEndpointsOperation(
	ctx context.Context, scope string, group string, _ []map[string]any,
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collNEGs, scope, group, "attachNetworkEndpoints")
}

func (m *Mock) detachGCPNetworkEndpointsOperation(
	ctx context.Context, scope string, group string, _ []map[string]any,
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collNEGs, scope, group, "detachNetworkEndpoints")
}

func (m *Mock) addGCPSecurityPolicyRuleOperation(
	ctx context.Context, scope string, policy string, _ map[string]any,
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collSecurityPolicies, scope, policy, "addRule")
}

func (m *Mock) patchGCPSecurityPolicyRuleOperation(
	ctx context.Context, scope string, policy string, _ int, _ map[string]any,
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collSecurityPolicies, scope, policy, "patchRule")
}

func (m *Mock) removeGCPSecurityPolicyRuleOperation(ctx context.Context, scope, policy string, _ int) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collSecurityPolicies, scope, policy, "removeRule")
}

func (m *Mock) addGCPSignedURLKeyOperation(
	ctx context.Context, collection string, scope string, name string, _ driver.GCPSignedURLKey,
) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collection, scope, name, "addSignedUrlKey")
}

func (m *Mock) deleteGCPSignedURLKeyOperation(ctx context.Context, collection, scope, name, _ string) (opdriver.Start, bool) {
	return m.resourceOperation(ctx, collection, scope, name, "deleteSignedUrlKey")
}
