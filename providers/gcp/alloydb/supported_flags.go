package alloydb

import (
	"context"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

// SupportedDatabaseFlags lists flags an instance can set. This is a sample of
// common ones, not Google's live list; create accepts other flags too.
func (*Mock) SupportedDatabaseFlags(context.Context) ([]rdsdriver.AlloyDBDatabaseFlag, error) {
	onOff := []string{"on", "off"}

	return []rdsdriver.AlloyDBDatabaseFlag{
		{Name: "alloydb.iam_authentication", ValueType: "STRING", AllowedValues: onOff},
		{Name: "google_columnar_engine.enabled", ValueType: "STRING", AllowedValues: onOff, RequiresDBRestart: true},
		{Name: "log_statement", ValueType: "STRING", AllowedValues: []string{"none", "ddl", "mod", "all"}},
		{Name: "max_connections", ValueType: "INTEGER", RequiresDBRestart: true, Min: 1000, Max: 240000},
		{Name: "work_mem", ValueType: "INTEGER", Min: 64, Max: 2147483647},
	}, nil
}
