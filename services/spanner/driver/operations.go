package driver

// OperationService is the Service of the operations Spanner records.
const OperationService = "spanner"

// OperationResult is the Result of a Spanner operation record: the resource as
// it was when the operation finished. At most one field is set.
type OperationResult struct {
	Instance *Instance `json:",omitempty"`
	Database *Database `json:",omitempty"`
	Backup   *Backup   `json:",omitempty"`
}

// OperationDetail is the Detail of a Spanner operation record: what the
// request asked for, which the operation's metadata repeats.
type OperationDetail struct {
	Statements   []string `json:",omitempty"` // update-ddl
	UpdateMask   []string `json:",omitempty"` // update-database
	SourceBackup string   `json:",omitempty"` // copy-backup
}
