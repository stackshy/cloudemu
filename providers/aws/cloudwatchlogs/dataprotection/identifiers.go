package dataprotection

// managedIdentifiers is every managed data identifier CloudWatch Logs
// accepts, as the name after managedARNPrefix in its ARN. AWS rejects a policy
// naming any other managed identifier. Only some of them mask here (see
// managedDetector); the rest are accepted and detect nothing.
//
// Source: the "Data identifier ARNs" tables under "Types of data that you can
// protect" in the CloudWatch Logs user guide.
var managedIdentifiers = map[string]bool{ //nolint:gochecknoglobals // fixed AWS catalog
	// Credentials.
	"AwsSecretKey": true, "OpenSshPrivateKey": true, "PgpPrivateKey": true, "PkcsPrivateKey": true,
	"PuttyPrivateKey": true,
	// Devices.
	"IpAddress": true,
	// Financial.
	"BankAccountNumber-DE": true, "BankAccountNumber-ES": true, "BankAccountNumber-FR": true,
	"BankAccountNumber-GB": true, "BankAccountNumber-IT": true, "BankAccountNumber-US": true,
	"CreditCardExpiration": true, "CreditCardNumber": true, "CreditCardSecurityCode": true,
	// Protected health information.
	"DrugEnforcementAgencyNumber-US": true, "HealthcareProcedureCode-US": true,
	"HealthInsuranceCardNumber-EU": true, "HealthInsuranceClaimNumber-US": true, "HealthInsuranceNumber-FR": true,
	"MedicareBeneficiaryNumber-US": true, "NationalDrugCode-US": true, "NationalInsuranceNumber-GB": true,
	"NationalProviderId-US": true, "NhsNumber-GB": true, "PersonalHealthNumber-CA": true,
	// Personally identifiable information.
	"Address": true, "CepCode-BR": true, "Cnpj-BR": true, "CpfCode-BR": true,
	"DriversLicense-AT": true, "DriversLicense-AU": true, "DriversLicense-BE": true, "DriversLicense-BG": true,
	"DriversLicense-CA": true, "DriversLicense-CY": true, "DriversLicense-CZ": true, "DriversLicense-DE": true,
	"DriversLicense-DK": true, "DriversLicense-EE": true, "DriversLicense-ES": true, "DriversLicense-FI": true,
	"DriversLicense-FR": true, "DriversLicense-GB": true, "DriversLicense-GR": true, "DriversLicense-HR": true,
	"DriversLicense-HU": true, "DriversLicense-IE": true, "DriversLicense-IT": true, "DriversLicense-LT": true,
	"DriversLicense-LU": true, "DriversLicense-LV": true, "DriversLicense-MT": true, "DriversLicense-NL": true,
	"DriversLicense-PL": true, "DriversLicense-PT": true, "DriversLicense-RO": true, "DriversLicense-SE": true,
	"DriversLicense-SI": true, "DriversLicense-SK": true, "DriversLicense-US": true,
	"ElectoralRollNumber-GB": true, "EmailAddress": true, "IndividualTaxIdentificationNumber-US": true,
	"InseeCode-FR": true, "LatLong": true, "Name": true,
	"NationalIdentificationNumber-DE": true, "NationalIdentificationNumber-ES": true,
	"NationalIdentificationNumber-IT": true, "NieNumber-ES": true, "NifNumber-ES": true,
	"PassportNumber-CA": true, "PassportNumber-DE": true, "PassportNumber-ES": true, "PassportNumber-FR": true,
	"PassportNumber-GB": true, "PassportNumber-IT": true, "PassportNumber-US": true, "PermanentResidenceNumber-CA": true,
	"PhoneNumber-BR": true, "PhoneNumber-DE": true, "PhoneNumber-ES": true, "PhoneNumber-FR": true,
	"PhoneNumber-GB": true, "PhoneNumber-IT": true, "PhoneNumber-US": true,
	"PostalCode-CA": true, "RgNumber-BR": true, "SocialInsuranceNumber-CA": true, "Ssn-ES": true, "Ssn-US": true,
	"TaxId-DE": true, "TaxId-ES": true, "TaxId-FR": true, "TaxId-GB": true,
	"VehicleIdentificationNumber": true, "ZipCode-US": true,
}
