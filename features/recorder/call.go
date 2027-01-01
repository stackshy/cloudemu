// Package recorder records the driver calls of a provider for later assertion.
//
//	rec := recorder.New(config.RealClock{})
//	cloud := cloudemu.NewAWS(config.WithInterceptors(rec))
package recorder

import "time"

// Call is one recorded driver call.
type Call struct {
	Cloud     string // aws, azure, gcp, oci, openshift, kubernetes
	Service   string // the capability, such as storage
	Native    string // the cloud's own service, such as s3
	Operation string
	Input     any // the arguments by name, a map[string]any
	Output    any // the value returned, or a []any for several
	Error     error
	Timestamp time.Time // when the call ended
	Duration  time.Duration
}
