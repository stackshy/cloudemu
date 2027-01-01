package databricks

// AuditView is the owner and history that every Unity Catalog object reports.
// It has the fields of the driver's Audit.
type AuditView struct {
	Owner     string `json:"owner"`
	CreatedBy string `json:"created_by"`
	UpdatedBy string `json:"updated_by"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}
