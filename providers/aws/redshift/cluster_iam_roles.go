package redshift

import (
	"context"
	"regexp"
	"slices"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	rdbdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// maxClusterIAMRoles is the Redshift quota of IAM roles associated with one
// cluster.
const maxClusterIAMRoles = 50

// Valid ModifyCluster Port ranges. Clusters on RG/RA3 nodes take 5431-5455 or
// 8191-8215; every other node type takes 1150-65535.
const (
	minPort         = 1150
	maxPort         = 65535
	modernPortLoA   = 5431
	modernPortHiA   = 5455
	modernPortLoB   = 8191
	modernPortHiB   = 8215
	maxClusterIDLen = 63
)

var clusterIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// ModifyClusterIamRoles adds and removes IAM roles on a cluster and optionally
// sets the default role (nil leaves it unchanged, "" clears it).
func (m *Mock) ModifyClusterIamRoles(
	_ context.Context, id string, add, remove []string, defaultRole *string,
) (*rdbdriver.Cluster, error) {
	if err := validateModifyRoleARNs(add, remove, defaultRole); err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	cluster, ok := m.clusters.Get(id)
	if !ok {
		return nil, cerrors.Newf(cerrors.NotFound, "Redshift cluster %q not found", id)
	}

	if m.clusterSettle.State(id, m.opts.Clock.Now(), cluster.State) != rdbdriver.StateAvailable {
		return nil, cerrors.Newf(cerrors.FailedPrecondition, "cluster %q is not in the available state", id)
	}

	roles, def, err := resolveRoles(&cluster, add, remove, defaultRole)
	if err != nil {
		return nil, err
	}

	cluster.IAMRoles = roles
	cluster.DefaultIAMRoleARN = def
	m.clusters.Set(id, cluster)

	return m.readClusterLocked(cluster), nil
}

func validateModifyRoleARNs(add, remove []string, defaultRole *string) error {
	for _, arn := range append(append([]string(nil), add...), remove...) {
		if err := validateRoleARN(arn); err != nil {
			return err
		}
	}

	if defaultRole != nil && *defaultRole != "" {
		return validateRoleARN(*defaultRole)
	}

	return nil
}

// resolveRoles computes the role list and default after a modify. Removing the
// current default clears it unless a new default is given.
func resolveRoles(cluster *rdbdriver.Cluster, add, remove []string, defaultRole *string) (roles []string, def string, err error) {
	roles, err = mergeRoles(cluster.IAMRoles, add, remove)
	if err != nil {
		return nil, "", err
	}

	def = cluster.DefaultIAMRoleARN
	if defaultRole != nil {
		def = *defaultRole
	} else if !containsString(roles, def) {
		def = ""
	}

	if def != "" && !containsString(roles, def) {
		return nil, "", cerrors.New(cerrors.InvalidArgument,
			"the default IAM role must be associated with the cluster")
	}

	return roles, def, nil
}

// mergeRoles returns current with remove dropped and add appended (a role
// already present is kept once).
func mergeRoles(current, add, remove []string) ([]string, error) {
	drop := stringSet(remove)
	out := make([]string, 0, len(current)+len(add))
	seen := map[string]struct{}{}

	for _, arn := range append(append([]string(nil), current...), add...) {
		if _, gone := drop[arn]; gone {
			continue
		}

		if _, dup := seen[arn]; dup {
			continue
		}

		seen[arn] = struct{}{}

		out = append(out, arn)
	}

	if len(out) > maxClusterIAMRoles {
		return nil, cerrors.Newf(cerrors.InvalidArgument,
			"cluster IAM role quota exceeded: at most %d roles can be associated", maxClusterIAMRoles)
	}

	return out, nil
}

// normalizeCreateRoles validates the CreateCluster IamRoles and default role.
func normalizeCreateRoles(roles []string, def string) ([]string, error) {
	merged, err := mergeRoles(nil, roles, nil)
	if err != nil {
		return nil, err
	}

	for _, arn := range merged {
		if err := validateRoleARN(arn); err != nil {
			return nil, err
		}
	}

	if def != "" {
		if err := validateRoleARN(def); err != nil {
			return nil, err
		}

		if !containsString(merged, def) {
			return nil, cerrors.New(cerrors.InvalidArgument,
				"the default IAM role must be associated with the cluster")
		}
	}

	return merged, nil
}

func validateRoleARN(arn string) error {
	parts := strings.SplitN(arn, ":", arnParts)
	if len(parts) != arnParts || parts[0] != arnScheme || parts[2] != "iam" ||
		!strings.HasPrefix(parts[5], "role/") || len(parts[5]) == len("role/") {
		return cerrors.Newf(cerrors.InvalidArgument, "invalid IAM role ARN %q", arn)
	}

	return nil
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}

	return false
}

// validatePort checks a ModifyCluster Port against the ranges for the node type.
func validatePort(port int, nodeType string) error {
	if strings.HasPrefix(nodeType, "ra3") || strings.HasPrefix(nodeType, "rg") {
		if (port >= modernPortLoA && port <= modernPortHiA) || (port >= modernPortLoB && port <= modernPortHiB) {
			return nil
		}

		return cerrors.Newf(cerrors.InvalidArgument,
			"port %d is invalid: clusters with %s nodes use 5431-5455 or 8191-8215", port, nodeType)
	}

	if port < minPort || port > maxPort {
		return cerrors.Newf(cerrors.InvalidArgument, "port %d is invalid: must be within 1150-65535", port)
	}

	return nil
}

// validateNewClusterID applies the Redshift cluster identifier rules.
func validateNewClusterID(id string) error {
	if len(id) > maxClusterIDLen || !clusterIDPattern.MatchString(id) ||
		strings.HasSuffix(id, "-") || strings.Contains(id, "--") {
		return cerrors.Newf(cerrors.InvalidArgument,
			"NewClusterIdentifier %q is invalid: 1-63 lowercase alphanumerics or hyphens, starting with a letter, "+
				"no trailing or consecutive hyphens", id)
	}

	return nil
}

// validateModifyIdentity checks the ModifyCluster Port and NewClusterIdentifier
// inputs against the cluster being modified. The caller holds m.mu.
func (m *Mock) validateModifyIdentity(cluster *rdbdriver.Cluster, input *rdbdriver.ModifyInstanceInput) error {
	if input.Port != 0 {
		if m.opts.DatabaseEngine != nil {
			return cerrors.New(cerrors.InvalidArgument, "Port cannot be changed on a cluster backed by a real engine")
		}

		nodeType := cluster.NodeType
		if input.NodeType != "" {
			nodeType = input.NodeType
		}

		if err := validatePort(input.Port, nodeType); err != nil {
			return err
		}
	}

	if input.NewClusterID == "" || input.NewClusterID == cluster.ID {
		return nil
	}

	if m.opts.DatabaseEngine != nil {
		return cerrors.New(cerrors.InvalidArgument, "a cluster backed by a real engine cannot be renamed")
	}

	if err := validateNewClusterID(input.NewClusterID); err != nil {
		return err
	}

	if m.clusters.Has(input.NewClusterID) {
		return cerrors.Newf(cerrors.AlreadyExists, "Redshift cluster %q already exists", input.NewClusterID)
	}

	return nil
}

// renameClusterLocked moves a cluster to newID, carrying its tags, audit
// logging and event-subscription source references. The caller holds m.mu and
// has checked that newID is free.
func (m *Mock) renameClusterLocked(cluster *rdbdriver.Cluster, newID string) {
	oldID, oldARN := cluster.ID, cluster.ARN

	cluster.ID = newID
	cluster.ARN = clusterARN(m.opts.Region, m.opts.AccountID, newID)
	cluster.Endpoint = endpointFor(newID)

	m.clusters.Delete(oldID)
	m.clusterSettle.Clear(oldID)

	if tags, ok := m.tagsByARN[oldARN]; ok {
		delete(m.tagsByARN, oldARN)
		m.tagsByARN[cluster.ARN] = tags
	}

	if status, ok := m.logging.Get(oldID); ok {
		m.logging.Delete(oldID)
		m.logging.Set(newID, status)
	}

	subs := m.eventSubs.All()
	for name := range subs {
		if sub := subs[name]; sub.SourceType != sourceCluster || !slices.Contains(sub.SourceIDs, oldID) {
			continue
		}

		m.eventSubs.Update(name, func(cur rdbdriver.RedshiftEventSubscription) rdbdriver.RedshiftEventSubscription {
			ids := make([]string, len(cur.SourceIDs))
			for i, src := range cur.SourceIDs {
				ids[i] = src
				if src == oldID {
					ids[i] = newID
				}
			}

			cur.SourceIDs = ids

			return cur
		})
	}
}
