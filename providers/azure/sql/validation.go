package sql

import (
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/azureidentity"
	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

const (
	reasonInvalidParameterValue  = "InvalidParameterValue"
	reasonInvalidPrimaryIdentity = "InvalidPrimaryIdentityId"

	enumNone     = "None"
	enumEnabled  = "Enabled"
	enumDisabled = "Disabled"
	skuBasic     = "Basic"
)

// validateServerCreate enforces the fields Azure requires only for a fresh
// logical-server create. Update requests may omit them.
func validateServerCreate(cfg *rdsdriver.ClusterConfig) error {
	switch {
	case cfg.Location == "":
		return invalidSQLParameter("location is required")
	case cfg.MasterUsername == "":
		return invalidSQLParameter("administratorLogin is required")
	case cfg.MasterUserPassword == "":
		return invalidSQLParameter("administratorLoginPassword is required")
	}

	return validateServerEnums(
		cfg.MinimalTLSVersion,
		cfg.PublicNetworkAccess,
		cfg.RestrictOutboundNetworkAccess,
	)
}

// validateServerEnums accepts empty values (the request omitted the field) and
// rejects any supplied value outside the Microsoft.Sql enums.
func validateServerEnums(tls, publicNetworkAccess, restrictOutbound string) error {
	switch {
	case tls != "" && !validMinimalTLSVersion(tls):
		return invalidSQLParameter("invalid minimalTlsVersion: " + tls)
	case publicNetworkAccess != "" && !validPublicNetworkAccess(publicNetworkAccess):
		return invalidSQLParameter("invalid publicNetworkAccess: " + publicNetworkAccess)
	case restrictOutbound != "" && !validRestrictOutboundNetworkAccess(restrictOutbound):
		return invalidSQLParameter("invalid restrictOutboundNetworkAccess: " + restrictOutbound)
	default:
		return nil
	}
}

func validMinimalTLSVersion(value string) bool {
	switch value {
	case enumNone, "1.0", "1.1", "1.2", "1.3":
		return true
	default:
		return false
	}
}

func validPublicNetworkAccess(value string) bool {
	switch value {
	case enumEnabled, enumDisabled, "SecuredByPerimeter":
		return true
	default:
		return false
	}
}

func validRestrictOutboundNetworkAccess(value string) bool {
	return value == enumEnabled || value == enumDisabled
}

// validateDatabaseConfig checks the Azure SQL database enums and service
// objective on both create and update. Empty optional values are valid: create
// fills defaults, while update preserves the stored value.
func validateDatabaseConfig(cfg *rdsdriver.DatabaseConfig) error {
	switch {
	case !validDatabaseSKU(cfg.SKUName):
		return invalidSQLParameter("invalid sku.name: " + cfg.SKUName)
	case !validCreateMode(cfg.CreateMode):
		return invalidSQLParameter("invalid createMode: " + cfg.CreateMode)
	case cfg.ReadScale != "" && cfg.ReadScale != enumEnabled && cfg.ReadScale != enumDisabled:
		return invalidSQLParameter("invalid readScale: " + cfg.ReadScale)
	default:
		return validateDatabaseIdentity(cfg.Identity)
	}
}

// validDatabaseSKU recognizes the standalone database service objectives:
// Basic, the Standard/Premium DTU series, and vCore GeneralPurpose,
// BusinessCritical, and Hyperscale names carrying a positive capacity.
func validDatabaseSKU(name string) bool {
	if name == "" || name == skuBasic {
		return true
	}

	switch {
	case strings.HasPrefix(name, "S"):
		capacity, ok := parseSKUCapacity(name[1:])

		return ok && capacity <= 12
	case strings.HasPrefix(name, "P"):
		capacity, ok := parseSKUCapacity(name[1:])

		return ok && capacity >= 1 && capacity <= 15
	default:
		tier, family, capacity := rdsdriver.ParseAzureSQLSKU(name)

		return tier != "" && family != "" && capacity > 0
	}
}

func parseSKUCapacity(value string) (int, bool) {
	if !isDigits(value) || (len(value) > 1 && value[0] == '0') {
		return 0, false
	}

	capacity, err := strconv.Atoi(value)

	return capacity, err == nil
}

func isDigits(value string) bool {
	if value == "" {
		return false
	}

	for i := range len(value) {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}

	return true
}

func validCreateMode(mode string) bool {
	switch mode {
	case "",
		"Copy",
		"Default",
		"OnlineSecondary",
		"PointInTimeRestore",
		"Recovery",
		"Restore",
		"RestoreExternalBackup",
		"RestoreExternalBackupSecondary",
		"RestoreLongTermRetentionBackup",
		"Secondary":
		return true
	default:
		return false
	}
}

func validateDatabaseIdentity(identity *azureidentity.Identity) error {
	if identity == nil {
		return nil
	}

	switch identity.Type {
	case "", enumNone, "UserAssigned":
		return nil
	default:
		return invalidSQLParameter("invalid database identity type: " + identity.Type)
	}
}

func validPrimaryUserAssignedIdentity(identity *azureidentity.Identity, primary string) bool {
	if identity == nil {
		return false
	}

	for id, value := range identity.UserAssigned {
		if value != nil && strings.EqualFold(id, primary) {
			return true
		}
	}

	return false
}

func invalidSQLParameter(message string) error {
	return cerrors.NewReason(cerrors.InvalidArgument, reasonInvalidParameterValue, message)
}
