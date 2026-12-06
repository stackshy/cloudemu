package aoss

import (
	"context"
	"crypto/rand"
	"fmt"
	"regexp"
	"slices"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/aoss/driver"
	netdriver "github.com/stackshy/cloudemu/v2/services/networking/driver"
)

const (
	vpceIDBytes          = 9
	maxSecurityGroupIDs  = 5
	maxBatchIDs          = 100
	maxListResults       = 100
	errCodeNotFound      = "NOT_FOUND"
	minNameLen           = 3
	maxNameLen           = 32
	minAccessSubnetCount = 1
)

var (
	resourceNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]+$`)
	subnetIDPattern     = regexp.MustCompile(`^subnet-([0-9a-f]{8}|[0-9a-f]{17})$`)
	vpcIDPattern        = regexp.MustCompile(`^vpc-[0-9a-z]*$`)
	sgIDPattern         = regexp.MustCompile(`^[\w+\-]+$`)
	vpceIDPattern       = regexp.MustCompile(`^vpce-[0-9a-z]*$`)
)

// NetworkResolver is the slice of the networking mock needed to validate the VPC,
// subnets and security groups a VPC endpoint names. Without it the ids are
// accepted unchecked.
type NetworkResolver interface {
	DescribeVPCs(ctx context.Context, ids []string) ([]netdriver.VPCInfo, error)
	DescribeSubnets(ctx context.Context, ids []string) ([]netdriver.SubnetInfo, error)
	DescribeSecurityGroups(ctx context.Context, ids []string) ([]netdriver.SecurityGroupInfo, error)
	CreateVPCEndpoint(ctx context.Context, cfg netdriver.VPCEndpointConfig) (*netdriver.VPCEndpoint, error)
	ModifyVPCEndpoint(ctx context.Context, id string, cfg netdriver.VPCEndpointConfig) (*netdriver.VPCEndpoint, error)
	DeleteVPCEndpoint(ctx context.Context, id string) error
}

// endpointType is the EC2 endpoint type OpenSearch Serverless provisions.
const endpointType = "Interface"

// SetNetworkResolver wires the networking mock in.
func (m *Mock) SetNetworkResolver(r NetworkResolver) {
	m.network = r
}

func newVpceID() string {
	b := make([]byte, vpceIDBytes)
	if _, err := rand.Read(b); err != nil {
		return "vpce-00000000000000000"
	}

	return fmt.Sprintf("vpce-%x", b)
}

func validateResourceName(name string) error {
	if len(name) < minNameLen || len(name) > maxNameLen || !resourceNamePattern.MatchString(name) {
		return validation("name %q must be %d-%d characters matching [a-z][a-z0-9-]+", name, minNameLen, maxNameLen)
	}

	return nil
}

func validateIDs(label string, ids []string, re *regexp.Regexp, maxItems int) error {
	if maxItems > 0 && len(ids) > maxItems {
		return validation("at most %d %s are allowed", maxItems, label)
	}

	for _, id := range ids {
		if !re.MatchString(id) {
			return validation("invalid %s value: %q", label, id)
		}
	}

	return nil
}

// checkNetwork verifies the VPC exists and every subnet and security group exists
// in that VPC. It calls another service, so no lock may be held.
func (m *Mock) checkNetwork(ctx context.Context, vpcID string, subnetIDs, sgIDs []string) error {
	if m.network == nil {
		return nil
	}

	if _, err := m.network.DescribeVPCs(ctx, []string{vpcID}); err != nil {
		return networkErr(err, "The vpc %s does not exist", vpcID)
	}

	if err := m.checkSubnets(ctx, vpcID, subnetIDs); err != nil {
		return err
	}

	return m.checkSecurityGroups(ctx, vpcID, sgIDs)
}

func (m *Mock) checkSubnets(ctx context.Context, vpcID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}

	subnets, err := m.network.DescribeSubnets(ctx, ids)
	if err != nil {
		return networkErr(err, "%s", cerrors.Message(err))
	}

	for i := range subnets {
		if subnets[i].VPCID != vpcID {
			return validation("subnet %s does not belong to vpc %s", subnets[i].ID, vpcID)
		}
	}

	return nil
}

func (m *Mock) checkSecurityGroups(ctx context.Context, vpcID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}

	sgs, err := m.network.DescribeSecurityGroups(ctx, ids)
	if err != nil {
		return networkErr(err, "%s", cerrors.Message(err))
	}

	for i := range sgs {
		if sgs[i].VPCID != vpcID {
			return validation("security group %s does not belong to vpc %s", sgs[i].ID, vpcID)
		}
	}

	return nil
}

func networkErr(err error, format string, args ...any) error {
	if cerrors.IsNotFound(err) {
		return validation(format, args...)
	}

	return err
}

func copyEndpoint(e *driver.VpcEndpoint) driver.VpcEndpoint {
	out := *e
	out.SubnetIDs = slices.Clone(e.SubnetIDs)
	out.SecurityGroupIDs = slices.Clone(e.SecurityGroupIDs)

	return out
}

func dedupe(in []string) []string {
	out := make([]string, 0, len(in))

	for _, s := range in {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}

	return out
}

// activate promotes a PENDING endpoint to ACTIVE; reads call it so an IaC waiter
// polling for ACTIVE completes on its first poll.
func (m *Mock) activate(id string) {
	m.vpcEndpoints.Update(id, func(e driver.VpcEndpoint) driver.VpcEndpoint {
		if e.Status == driver.VpcEndpointPending {
			e.Status = driver.VpcEndpointActive
		}

		return e
	})
}

// CreateVpcEndpoint creates an interface VPC endpoint in the PENDING state.
func (m *Mock) CreateVpcEndpoint(ctx context.Context, in *driver.CreateVpcEndpointInput) (*driver.VpcEndpoint, error) {
	if err := validateResourceName(in.Name); err != nil {
		return nil, err
	}

	if !vpcIDPattern.MatchString(in.VpcID) {
		return nil, validation("invalid vpcId: %q", in.VpcID)
	}

	if len(in.SubnetIDs) < minAccessSubnetCount {
		return nil, validation("at least one subnet id is required")
	}

	if err := validateIDs("subnetIds", in.SubnetIDs, subnetIDPattern, 0); err != nil {
		return nil, err
	}

	if err := validateIDs("securityGroupIds", in.SecurityGroupIDs, sgIDPattern, maxSecurityGroupIDs); err != nil {
		return nil, err
	}

	subnets, sgs := dedupe(in.SubnetIDs), dedupe(in.SecurityGroupIDs)

	if err := m.checkNetwork(ctx, in.VpcID, subnets, sgs); err != nil {
		return nil, err
	}

	for existing := range m.vpcEndpoints.Filter(func(_ string, e driver.VpcEndpoint) bool { return e.Name == in.Name }) {
		return nil, conflict("vpc endpoint with name %q already exists (%s)", in.Name, existing)
	}

	id, err := m.provisionEndpoint(ctx, in.VpcID, subnets, sgs)
	if err != nil {
		return nil, err
	}

	now := m.now()
	ep := driver.VpcEndpoint{
		ID: id, Name: in.Name, VpcID: in.VpcID, Status: driver.VpcEndpointPending,
		SubnetIDs: subnets, SecurityGroupIDs: sgs, CreatedDate: now, LastModifiedDate: now,
	}
	m.vpcEndpoints.Set(ep.ID, ep)

	out := copyEndpoint(&ep)

	return &out, nil
}

// BatchGetVpcEndpoint returns the requested endpoints, reporting unknown ids in errs.
func (m *Mock) BatchGetVpcEndpoint(
	_ context.Context, ids []string,
) (details []driver.VpcEndpoint, errs []driver.VpcEndpointError, err error) {
	if len(ids) == 0 || len(ids) > maxBatchIDs {
		return nil, nil, validation("ids must contain between 1 and %d items", maxBatchIDs)
	}

	if verr := validateIDs("ids", ids, vpceIDPattern, 0); verr != nil {
		return nil, nil, verr
	}

	for _, id := range ids {
		m.activate(id)

		ep, ok := m.vpcEndpoints.Get(id)
		if !ok {
			errs = append(errs, driver.VpcEndpointError{
				ID: id, ErrorCode: errCodeNotFound, ErrorMessage: "The specified VPC endpoint is not found.",
			})

			continue
		}

		details = append(details, copyEndpoint(&ep))
	}

	return details, errs, nil
}

// ListVpcEndpoints lists endpoints, optionally filtered by status.
func (m *Mock) ListVpcEndpoints(
	_ context.Context, filterStatus string, page driver.Page,
) (eps []driver.VpcEndpoint, nextToken string, err error) {
	if verr := validatePage(page); verr != nil {
		return nil, "", verr
	}

	for _, id := range m.vpcEndpoints.Keys() {
		m.activate(id)
	}

	stored := m.vpcEndpoints.SortedValues()
	filtered := make([]driver.VpcEndpoint, 0, len(stored))

	for i := range stored {
		if filterStatus != "" && stored[i].Status != filterStatus {
			continue
		}

		filtered = append(filtered, stored[i])
	}

	start, end, next := paginate(len(filtered), page)

	out := make([]driver.VpcEndpoint, 0, end-start)
	for i := start; i < end; i++ {
		out = append(out, copyEndpoint(&filtered[i]))
	}

	return out, next, nil
}

func validatePage(page driver.Page) error {
	if page.MaxResults < 0 || page.MaxResults > maxListResults {
		return validation("maxResults must be between 1 and %d", maxListResults)
	}

	return nil
}

// UpdateVpcEndpoint adds and removes subnets and security groups.
func (m *Mock) UpdateVpcEndpoint(ctx context.Context, in *driver.UpdateVpcEndpointInput) (*driver.VpcEndpoint, error) {
	if err := validateUpdateVpcEndpoint(in); err != nil {
		return nil, err
	}

	m.activate(in.ID)

	cur, ok := m.vpcEndpoints.Get(in.ID)
	if !ok {
		return nil, notFound("vpc endpoint %q not found", in.ID)
	}

	if cur.Status != driver.VpcEndpointActive && cur.Status != driver.VpcEndpointFailed {
		return nil, conflict("vpc endpoint %q is in state %s", in.ID, cur.Status)
	}

	if err := m.checkNetwork(ctx, cur.VpcID, in.AddSubnetIDs, in.AddSecurityGroupIDs); err != nil {
		return nil, err
	}

	subnets, sgs, err := resolveEndpointSets(&cur, in)
	if err != nil {
		return nil, err
	}

	if m.network != nil {
		if _, err = m.network.ModifyVPCEndpoint(ctx, in.ID, netdriver.VPCEndpointConfig{
			SubnetIDs: subnets, SecurityGroupIDs: sgs,
		}); err != nil && !cerrors.IsNotFound(err) {
			return nil, err
		}
	}

	var updated driver.VpcEndpoint

	m.vpcEndpoints.Update(in.ID, func(e driver.VpcEndpoint) driver.VpcEndpoint {
		e.SubnetIDs, e.SecurityGroupIDs = subnets, sgs
		e.LastModifiedDate = m.now()
		updated = e

		return e
	})

	out := copyEndpoint(&updated)

	return &out, nil
}

// resolveEndpointSets applies the add/remove lists to the endpoint's subnets and
// security groups and enforces the resulting limits.
func resolveEndpointSets(cur *driver.VpcEndpoint, in *driver.UpdateVpcEndpointInput) (subnets, sgs []string, err error) {
	subnets, err = applyChange("subnet", cur.SubnetIDs, in.AddSubnetIDs, in.RemoveSubnetIDs)
	if err != nil {
		return nil, nil, err
	}

	sgs, err = applyChange("security group", cur.SecurityGroupIDs, in.AddSecurityGroupIDs, in.RemoveSecurityGroupIDs)
	if err != nil {
		return nil, nil, err
	}

	if len(subnets) < minAccessSubnetCount {
		return nil, nil, validation("a vpc endpoint must keep at least one subnet")
	}

	if len(sgs) > maxSecurityGroupIDs {
		return nil, nil, validation("at most %d security groups are allowed", maxSecurityGroupIDs)
	}

	return subnets, sgs, nil
}

func validateUpdateVpcEndpoint(in *driver.UpdateVpcEndpointInput) error {
	if !vpceIDPattern.MatchString(in.ID) {
		return validation("invalid id: %q", in.ID)
	}

	for _, v := range [][]string{in.AddSubnetIDs, in.RemoveSubnetIDs} {
		if err := validateIDs("subnetIds", v, subnetIDPattern, 0); err != nil {
			return err
		}
	}

	for _, v := range [][]string{in.AddSecurityGroupIDs, in.RemoveSecurityGroupIDs} {
		if err := validateIDs("securityGroupIds", v, sgIDPattern, maxSecurityGroupIDs); err != nil {
			return err
		}
	}

	return nil
}

// applyChange removes then adds ids; removing an id that is not a member is invalid.
func applyChange(label string, current, add, remove []string) ([]string, error) {
	out := slices.Clone(current)

	for _, id := range remove {
		i := slices.Index(out, id)
		if i < 0 {
			return nil, validation("%s %s is not associated with the endpoint", label, id)
		}

		out = slices.Delete(out, i, i+1)
	}

	for _, id := range add {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}

	return out, nil
}

// DeleteVpcEndpoint deletes an endpoint; the returned detail carries DELETING.
func (m *Mock) DeleteVpcEndpoint(ctx context.Context, id string) (*driver.VpcEndpoint, error) {
	if !vpceIDPattern.MatchString(id) {
		return nil, validation("invalid id: %q", id)
	}

	m.activate(id)

	ep, ok := m.vpcEndpoints.Get(id)
	if !ok {
		return nil, notFound("vpc endpoint %q not found", id)
	}

	if ep.Status != driver.VpcEndpointActive && ep.Status != driver.VpcEndpointFailed {
		return nil, conflict("vpc endpoint %q is in state %s", id, ep.Status)
	}

	if m.network != nil {
		if err := m.network.DeleteVPCEndpoint(ctx, id); err != nil && !cerrors.IsNotFound(err) {
			return nil, err
		}
	}

	m.vpcEndpoints.Delete(id)

	ep.Status = driver.VpcEndpointDeleting
	out := copyEndpoint(&ep)

	return &out, nil
}

// provisionEndpoint creates the EC2 interface endpoint that backs an OpenSearch
// Serverless VPC endpoint, as the real service does, and returns its id. Real
// clients (the Terraform provider waits on it) look the same id up through EC2
// DescribeVpcEndpoints. Without a networking mock a standalone id is minted.
func (m *Mock) provisionEndpoint(ctx context.Context, vpcID string, subnets, sgs []string) (string, error) {
	if m.network == nil {
		return newVpceID(), nil
	}

	ec2ep, err := m.network.CreateVPCEndpoint(ctx, netdriver.VPCEndpointConfig{
		VPCID: vpcID, ServiceName: fmt.Sprintf("com.amazonaws.%s.aoss", m.opts.Region),
		EndpointType: endpointType, SubnetIDs: subnets, SecurityGroupIDs: sgs,
	})
	if err != nil {
		return "", err
	}

	return ec2ep.ID, nil
}
