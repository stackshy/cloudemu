package driver

// Azure SQL database error codes carried as the reason of an InvalidArgument.
// https://learn.microsoft.com/en-us/rest/api/sql/databases/create-or-update?view=rest-sql-2023-08-01
// https://learn.microsoft.com/en-us/rest/api/sql/databases/delete?view=rest-sql-2023-08-01
const (
	// AzureReasonRestoreNotSupportedForSystemDB refuses a point-in-time
	// restore whose source is a system database such as master.
	AzureReasonRestoreNotSupportedForSystemDB = "RestoreNotSupportedForSystemDb"
	// AzureReasonRestoreIneligibleDatabaseName refuses a restore whose target
	// is a reserved system database name such as master.
	AzureReasonRestoreIneligibleDatabaseName = "RestoreIneligibleDatabaseName"
	// AzureReasonCannotUseReservedDatabaseName refuses an operation on a
	// reserved system database name such as master.
	AzureReasonCannotUseReservedDatabaseName = "CannotUseReservedDatabaseName"
	// AzureReasonAttemptedEncryptionOnSystemDatabase refuses transparent data
	// encryption or decryption of a system database such as master.
	AzureReasonAttemptedEncryptionOnSystemDatabase = "AttemptedEncryptionOnSystemDatabase"
)
