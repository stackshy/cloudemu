package gke

import (
	"encoding/json"
	"strings"

	gkedriver "github.com/stackshy/cloudemu/v2/services/gke/driver"
)

// clusterUpdateTarget is where a ClusterUpdate field lands on the Cluster.
// member, when set, names the member of the update value that is stored.
type clusterUpdateTarget struct {
	path   string
	member string
}

// clusterUpdateTable lists every ClusterUpdate field stored as sent: the field,
// the Cluster field it changes and, when only one member of the value is stored,
// that member. Fields with behavior of their own are typed on clusterUpdate.
const clusterUpdateTable = `
additionalPodRangesConfig ipAllocationPolicy.additionalPodRangesConfig
desiredAdditionalIpRangesConfig ipAllocationPolicy.additionalIpRangesConfigs additionalIpRangesConfigs
desiredAnonymousAuthenticationConfig anonymousAuthenticationConfig
desiredAuthenticatorGroupsConfig authenticatorGroupsConfig
desiredAutoIpamConfig ipAllocationPolicy.autoIpamConfig
desiredAutopilotClusterPolicyConfig autopilot.clusterPolicyConfig
desiredAutopilotWorkloadPolicyConfig autopilot.workloadPolicyConfig
desiredBinaryAuthorization binaryAuthorization
desiredClusterAutoscaling autoscaling
desiredCompliancePostureConfig compliancePostureConfig
desiredContainerdConfig nodePoolDefaults.nodeConfigDefaults.containerdConfig
desiredControlPlaneEgress controlPlaneEgress
desiredCostManagementConfig costManagementConfig
desiredDatabaseEncryption databaseEncryption
desiredDatapathProvider networkConfig.datapathProvider
desiredDefaultEnablePrivateNodes networkConfig.defaultEnablePrivateNodes
desiredDefaultSnatStatus networkConfig.defaultSnatStatus
desiredDisableL4LbFirewallReconciliation networkConfig.disableL4LbFirewallReconciliation
desiredDnsConfig networkConfig.dnsConfig
desiredEmulatedVersion currentEmulatedVersion
desiredEnableCiliumClusterwideNetworkPolicy networkConfig.enableCiliumClusterwideNetworkPolicy
desiredEnableFqdnNetworkPolicy networkConfig.enableFqdnNetworkPolicy
desiredEnableMultiNetworking networkConfig.enableMultiNetworking
desiredEnablePrivateEndpoint privateClusterConfig.enablePrivateEndpoint
desiredEnterpriseConfig enterpriseConfig
desiredFleet fleet
desiredGatewayApiConfig networkConfig.gatewayApiConfig
desiredGcfsConfig nodePoolDefaults.nodeConfigDefaults.gcfsConfig
desiredIdentityServiceConfig identityServiceConfig
desiredInTransitEncryptionConfig networkConfig.inTransitEncryptionConfig
desiredIntraNodeVisibilityConfig networkConfig.enableIntraNodeVisibility enabled
desiredK8sBetaApis enableK8sBetaApis
desiredL4ilbSubsettingConfig networkConfig.enableL4ilbSubsetting enabled
desiredLoggingConfig loggingConfig
desiredManagedMachineLearningDiagnosticsConfig managedMachineLearningDiagnosticsConfig
desiredManagedOpentelemetryConfig managedOpentelemetryConfig
desiredMeshCertificates meshCertificates
desiredMonitoringConfig monitoringConfig
desiredNetworkPerformanceConfig networkConfig.networkPerformanceConfig
desiredNetworkTierConfig ipAllocationPolicy.networkTierConfig
desiredNodeCreationConfig nodeCreationConfig
desiredNodeKubeletConfig nodePoolDefaults.nodeConfigDefaults.nodeKubeletConfig
desiredNodePoolAutoConfigKubeletConfig nodePoolAutoConfig.nodeKubeletConfig
desiredNodePoolAutoConfigLinuxNodeConfig nodePoolAutoConfig.linuxNodeConfig
desiredNodePoolAutoConfigNetworkTags nodePoolAutoConfig.networkTags
desiredNodePoolAutoConfigResourceManagerTags nodePoolAutoConfig.resourceManagerTags
desiredNodePoolLoggingConfig nodePoolDefaults.nodeConfigDefaults.loggingConfig
desiredNotificationConfig notificationConfig
desiredParentProductConfig parentProductConfig
desiredPodAutoscaling podAutoscaling
desiredPrivateClusterConfig privateClusterConfig
desiredPrivateIpv6GoogleAccess networkConfig.privateIpv6GoogleAccess
desiredPrivilegedAdmissionConfig autopilot.privilegedAdmissionConfig
desiredRbacBindingConfig rbacBindingConfig
desiredResourceUsageExportConfig resourceUsageExportConfig
desiredRollbackSafeUpgrade rollbackSafeUpgrade
desiredSecretManagerConfig secretManagerConfig
desiredSecretSyncConfig secretSyncConfig
desiredSecurityPostureConfig securityPostureConfig
desiredServiceExternalIpsConfig networkConfig.serviceExternalIpsConfig
desiredShieldedNodes shieldedNodes
desiredStackType ipAllocationPolicy.stackType
desiredUserManagedKeysConfig userManagedKeysConfig
desiredVerticalPodAutoscaling verticalPodAutoscaling
enableK8sBetaApis enableK8sBetaApis
gkeAutoUpgradeConfig gkeAutoUpgradeConfig
userManagedKeysConfig userManagedKeysConfig
`

// clusterUpdateFields is clusterUpdateTable by field name.
var clusterUpdateFields = parseUpdateTable(clusterUpdateTable) //nolint:gochecknoglobals // read-only table.

func parseUpdateTable(table string) map[string]clusterUpdateTarget {
	out := map[string]clusterUpdateTarget{}

	for _, line := range strings.Split(strings.TrimSpace(table), "\n") {
		f := strings.Fields(line)
		target := clusterUpdateTarget{path: f[1]}

		if len(f) > 2 { //nolint:mnd // the optional member column
			target.member = f[2]
		}

		out[f[0]] = target
	}

	return out
}

// mergedClusterFields are the blocks whose update carries only the members to
// change.
var mergedClusterFields = map[string]bool{"desiredPrivateClusterConfig": true} //nolint:gochecknoglobals // read-only table.

// clusterPatches turns the stored-as-sent members of a ClusterUpdate into
// patches of the Cluster.
func clusterPatches(raw map[string]json.RawMessage) []gkedriver.FieldPatch {
	var out []gkedriver.FieldPatch

	for field, value := range raw {
		target, ok := clusterUpdateFields[field]
		if !ok {
			continue
		}

		if target.member != "" {
			value = memberOf(value, target.member)
		}

		path := strings.Split(target.path, ".")

		if mergedClusterFields[field] {
			for k, v := range objectOf(value) {
				out = append(out, gkedriver.FieldPatch{Path: append(append([]string(nil), path...), k), Value: v})
			}

			continue
		}

		out = append(out, gkedriver.FieldPatch{Path: path, Value: value})
	}

	return out
}

func objectOf(raw json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(raw, &obj)

	return obj
}

// memberOf returns a member of the object raw. An absent boolean member is
// false, which proto3 JSON leaves out.
func memberOf(raw json.RawMessage, member string) json.RawMessage {
	if v, ok := objectOf(raw)[member]; ok {
		return v
	}

	return json.RawMessage(`false`)
}
