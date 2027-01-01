package driver

// Azure SQL database error codes carried as the reason of an InvalidArgument.
// https://learn.microsoft.com/en-us/rest/api/sql/databases/create-or-update?view=rest-sql-2023-08-01
// https://learn.microsoft.com/en-us/rest/api/sql/databases/delete?view=rest-sql-2023-08-01
const (
	// AzureReasonRestoreNotSupportedForSystemDb refuses a point-in-time
	// restore whose source is a system database such as master.
	AzureReasonRestoreNotSupportedForSystemDb = "RestoreNotSupportedForSystemDb"
	// AzureReasonCannotUseReservedDatabaseName refuses an operation on a
	// reserved system database name such as master.
	AzureReasonCannotUseReservedDatabaseName = "CannotUseReservedDatabaseName"
)
