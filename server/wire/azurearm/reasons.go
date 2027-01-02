package azurearm

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
)

// The ARM codes a resource provider refuses a request with. Each is a reason and
// the code of the answer, and ARM gives it one status.
// https://learn.microsoft.com/en-us/azure/azure-resource-manager/troubleshooting/common-deployment-errors
const (
	ReasonAccountNameInvalid                                 = "AccountNameInvalid"
	ReasonBadRequest                                         = "BadRequest"
	ReasonCannotDeleteResource                               = "CannotDeleteResource"
	ReasonConflict                                           = "Conflict"
	ReasonConflictError                                      = "ConflictError"
	ReasonConflictingUserInput                               = "ConflictingUserInput"
	ReasonContainerNotFound                                  = "ContainerNotFound"
	ReasonContainerOperationFailure                          = "ContainerOperationFailure"
	ReasonDeploymentCannotBeCancelled                        = "DeploymentCannotBeCancelled"
	ReasonDeploymentNotFound                                 = "DeploymentNotFound"
	ReasonDeploymentOperationNotFound                        = "DeploymentOperationNotFound"
	ReasonExternalAdministratorLoginSameAsSQLAdmin           = "ExternalAdministratorLoginSameAsSqlAdmin"
	ReasonExternalAdministratorPrincipalType                 = "ExternalAdministratorPrincipalType"
	ReasonFirewallPolicyInUse                                = "FirewallPolicyInUse"
	ReasonForbidden                                          = "Forbidden"
	ReasonInUseLoadBalancerCannotBeDeleted                   = "InUseLoadBalancerCannotBeDeleted"
	ReasonInUseNatGatewayCannotBeDeleted                     = "InUseNatGatewayCannotBeDeleted"
	ReasonInUseNetworkSecurityGroupCannotBeDeleted           = "InUseNetworkSecurityGroupCannotBeDeleted"
	ReasonInUseRouteTableCannotBeDeleted                     = "InUseRouteTableCannotBeDeleted"
	ReasonInUseSubnetCannotBeDeleted                         = "InUseSubnetCannotBeDeleted"
	ReasonInternalServerError                                = "InternalServerError"
	ReasonInvalidAction                                      = "InvalidAction"
	ReasonInvalidCIDRNotation                                = "InvalidCIDRNotation"
	ReasonInvalidExternalAdministratorLogin                  = "InvalidExternalAdministratorLogin"
	ReasonInvalidExternalAdministratorSid                    = "InvalidExternalAdministratorSid"
	ReasonInvalidExternalAdministratorTenantID               = "InvalidExternalAdministratorTenantId"
	ReasonInvalidFilterInQueryString                         = "InvalidFilterInQueryString"
	ReasonInvalidLocation                                    = "InvalidLocation"
	ReasonInvalidManagementPolicyRule                        = "InvalidManagementPolicyRule"
	ReasonInvalidOperation                                   = "InvalidOperation"
	ReasonInvalidParameterValue                              = "InvalidParameterValue"
	ReasonInvalidPath                                        = "InvalidPath"
	ReasonInvalidPrimaryIdentityID                           = "InvalidPrimaryIdentityId"
	ReasonInvalidQueryParameterValue                         = "InvalidQueryParameterValue"
	ReasonInvalidRequest                                     = "InvalidRequest"
	ReasonInvalidRequestBody                                 = "InvalidRequestBody"
	ReasonInvalidRequestContent                              = "InvalidRequestContent"
	ReasonInvalidResourceGroupLocation                       = "InvalidResourceGroupLocation"
	ReasonInvalidResourceGroupName                           = "InvalidResourceGroupName"
	ReasonInvalidResourceLocation                            = "InvalidResourceLocation"
	ReasonInvalidResourceNamespace                           = "InvalidResourceNamespace"
	ReasonInvalidResourceReference                           = "InvalidResourceReference"
	ReasonInvalidResourceType                                = "InvalidResourceType"
	ReasonInvalidServerAzureADAdminDeleteOperation           = "InvalidServerAzureADAdminDeleteOperation"
	ReasonInvalidSkuName                                     = "InvalidSkuName"
	ReasonInvalidTransparentDataEncryptionUpdateRequest      = "InvalidTransparentDataEncryptionUpdateRequest"
	ReasonInvalidValuesForRequestParameters                  = "InvalidValuesForRequestParameters"
	ReasonJobExecutionNotFound                               = "JobExecutionNotFound"
	ReasonKeyNotFound                                        = "KeyNotFound"
	ReasonLocationNotAvailableForResourceGroup               = "LocationNotAvailableForResourceGroup"
	ReasonLocationNotAvailableForResourceType                = "LocationNotAvailableForResourceType"
	ReasonLocationRequired                                   = "LocationRequired"
	ReasonManagedEnvironmentHasContainerApps                 = "ManagedEnvironmentHasContainerApps"
	ReasonManagedEnvironmentNotFound                         = "ManagedEnvironmentNotFound"
	ReasonManagementPolicyNotFound                           = "ManagementPolicyNotFound"
	ReasonMethodNotAllowed                                   = "MethodNotAllowed"
	ReasonMethodNotAllowedInPricingTier                      = "MethodNotAllowedInPricingTier"
	ReasonMissingExternalAdministratorWithAzureADOnlyAuth    = "MissingExternalAdministratorWithAadOnlyAuth"
	ReasonMissingRequiredParameter                           = "MissingRequiredParameter"
	ReasonNetcfgSubnetRangeOutsideVnet                       = "NetcfgSubnetRangeOutsideVnet"
	ReasonNetcfgSubnetRangesOverlap                          = "NetcfgSubnetRangesOverlap"
	ReasonNetworkInterfaceNotFound                           = "NetworkInterfaceNotFound"
	ReasonNetworkWatcherCountLimitReached                    = "NetworkWatcherCountLimitReached"
	ReasonNicInUse                                           = "NicInUse"
	ReasonNoRegisteredProvider                               = "NoRegisteredProviderFound"
	ReasonNotFound                                           = "NotFound"
	ReasonOperationNotAllowed                                = "OperationNotAllowed"
	ReasonOperationNotSupported                              = "OperationNotSupported"
	ReasonOutOfRangeInput                                    = "OutOfRangeInput"
	ReasonParentResourceNotFound                             = "ParentResourceNotFound"
	ReasonPayloadTooLarge                                    = "PayloadTooLarge"
	ReasonPropertyChangeNotAllowed                           = "PropertyChangeNotAllowed"
	ReasonPublicIPAddressCannotBeAssignedToMultipleIPConfigs = "PublicIPAddressCannotBeAssignedToMultipleIpConfigs"
	ReasonPublicIPAddressCannotBeDeleted                     = "PublicIPAddressCannotBeDeleted"
	ReasonPublicIPAddressInUse                               = "PublicIPAddressInUse"
	ReasonQueueNameInvalid                                   = "QueueNameInvalid"
	ReasonQueueNotFound                                      = "QueueNotFound"
	ReasonRequestEntityTooLarge                              = "RequestEntityTooLarge"
	ReasonSecurityRuleConflict                               = "SecurityRuleConflict"
	ReasonSecurityRuleInvalidPriority                        = "SecurityRuleInvalidPriority"
	ReasonServiceAlreadyExists                               = "ServiceAlreadyExists"
	ReasonServiceAlreadyExistsInSoftDeletedState             = "ServiceAlreadyExistsInSoftDeletedState"
	ReasonSourceDatabaseNotFound                             = "SourceDatabaseNotFound"
	ReasonStandardSkuPublicIPAddressesCannotBeDynamic        = "StandardSkuPublicIPAddressesCannotBeDynamic"
	ReasonStorageAccountAlreadyTaken                         = "StorageAccountAlreadyTaken"
	ReasonStorageAccountInAnotherResourceGroup               = "StorageAccountInAnotherResourceGroup"
	ReasonTableNotFound                                      = "TableNotFound"
	ReasonTargetElasticPoolDoesNotExist                      = "TargetElasticPoolDoesNotExist"
	ReasonUnauthorized                                       = "Unauthorized"
	ReasonValidationError                                    = "ValidationError"
	ReasonVaultNameNotValid                                  = "VaultNameNotValid"
	ReasonVnetAddressSpacesOverlap                           = "VnetAddressSpacesOverlap"
)

// providerReasons holds the status of every code above.
func providerReasons() wire.Table[Entry] {
	return wire.Table[Entry]{Reasons: wire.Reasons(map[int][]string{
		http.StatusBadRequest: {
			ReasonAccountNameInvalid,
			ReasonBadRequest,
			ReasonContainerOperationFailure,
			ReasonExternalAdministratorLoginSameAsSQLAdmin,
			ReasonExternalAdministratorPrincipalType,
			ReasonFirewallPolicyInUse,
			ReasonInUseLoadBalancerCannotBeDeleted,
			ReasonInUseNatGatewayCannotBeDeleted,
			ReasonInUseNetworkSecurityGroupCannotBeDeleted,
			ReasonInUseRouteTableCannotBeDeleted,
			ReasonInUseSubnetCannotBeDeleted,
			ReasonInvalidAction,
			ReasonInvalidCIDRNotation,
			ReasonInvalidExternalAdministratorLogin,
			ReasonInvalidExternalAdministratorSid,
			ReasonInvalidExternalAdministratorTenantID,
			ReasonInvalidFilterInQueryString,
			ReasonInvalidLocation,
			ReasonInvalidManagementPolicyRule,
			ReasonInvalidOperation,
			ReasonInvalidParameterValue,
			ReasonInvalidPath,
			ReasonInvalidPrimaryIdentityID,
			ReasonInvalidQueryParameterValue,
			ReasonInvalidRequest,
			ReasonInvalidRequestBody,
			ReasonInvalidRequestContent,
			ReasonInvalidResourceGroupName,
			ReasonInvalidResourceReference,
			ReasonInvalidServerAzureADAdminDeleteOperation,
			ReasonInvalidSkuName,
			ReasonInvalidTransparentDataEncryptionUpdateRequest,
			ReasonInvalidValuesForRequestParameters,
			ReasonLocationNotAvailableForResourceGroup,
			ReasonLocationNotAvailableForResourceType,
			ReasonLocationRequired,
			ReasonMethodNotAllowedInPricingTier,
			ReasonMissingExternalAdministratorWithAzureADOnlyAuth,
			ReasonMissingRequiredParameter,
			ReasonNetcfgSubnetRangeOutsideVnet,
			ReasonNetcfgSubnetRangesOverlap,
			ReasonNetworkInterfaceNotFound,
			ReasonNetworkWatcherCountLimitReached,
			ReasonNicInUse,
			ReasonNoRegisteredProvider,
			ReasonOperationNotSupported,
			ReasonOutOfRangeInput,
			ReasonPublicIPAddressCannotBeAssignedToMultipleIPConfigs,
			ReasonPublicIPAddressCannotBeDeleted,
			ReasonPublicIPAddressInUse,
			ReasonQueueNameInvalid,
			ReasonSecurityRuleConflict,
			ReasonSecurityRuleInvalidPriority,
			ReasonStandardSkuPublicIPAddressesCannotBeDynamic,
			ReasonTargetElasticPoolDoesNotExist,
			ReasonValidationError,
			ReasonVaultNameNotValid,
			ReasonVnetAddressSpacesOverlap,
		},
		http.StatusUnauthorized: {
			ReasonUnauthorized,
		},
		http.StatusForbidden: {
			ReasonForbidden,
		},
		http.StatusNotFound: {
			ReasonContainerNotFound,
			ReasonDeploymentNotFound,
			ReasonDeploymentOperationNotFound,
			ReasonInvalidResourceNamespace,
			ReasonInvalidResourceType,
			ReasonJobExecutionNotFound,
			ReasonKeyNotFound,
			ReasonManagedEnvironmentNotFound,
			ReasonManagementPolicyNotFound,
			ReasonNotFound,
			ReasonParentResourceNotFound,
			ReasonQueueNotFound,
			ReasonSourceDatabaseNotFound,
			ReasonTableNotFound,
		},
		http.StatusMethodNotAllowed: {
			ReasonMethodNotAllowed,
		},
		http.StatusConflict: {
			ReasonCannotDeleteResource,
			ReasonConflict,
			ReasonConflictError,
			ReasonConflictingUserInput,
			ReasonDeploymentCannotBeCancelled,
			ReasonInvalidResourceGroupLocation,
			ReasonInvalidResourceLocation,
			ReasonManagedEnvironmentHasContainerApps,
			ReasonOperationNotAllowed,
			ReasonPropertyChangeNotAllowed,
			ReasonServiceAlreadyExists,
			ReasonServiceAlreadyExistsInSoftDeletedState,
			ReasonStorageAccountAlreadyTaken,
			ReasonStorageAccountInAnotherResourceGroup,
		},
		http.StatusRequestEntityTooLarge: {
			ReasonPayloadTooLarge,
			ReasonRequestEntityTooLarge,
		},
		http.StatusInternalServerError: {
			ReasonInternalServerError,
		},
	}, func(status int, code string) Entry { return Entry{Status: status, Code: code} })}
}
