package driver

// The codec families an operation can be rendered in.
const (
	// KindLRO is a google.longrunning.Operation.
	KindLRO = "lro"
	// KindCompute is a compute#operation.
	KindCompute = "compute"
	// KindSQLAdmin is a Cloud SQL sql#operation.
	KindSQLAdmin = "sqladmin"
	// KindARM is an ARM operation polled at its Azure-AsyncOperation URL, and
	// at its Location URL when it has a ResultPath.
	KindARM = "arm"
	// KindARMOpLocation is an ARM operation polled at its Operation-Location URL.
	KindARMOpLocation = "arm-oplocation"
	// KindWorkRequest is an OCI work request.
	KindWorkRequest = "workrequest"
)

// Kinds returns every codec family.
func Kinds() []string {
	return []string{KindLRO, KindCompute, KindSQLAdmin, KindARM, KindARMOpLocation, KindWorkRequest}
}

// Listed reports whether the cloud of kind lists its operations. ARM has no
// such list: a client reaches an operation only at the URL it was given.
func Listed(kind string) bool { return kind != KindARM && kind != KindARMOpLocation }
