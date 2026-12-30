// archguard:path services/dns/dns.go
package dns

import "github.com/stackshy/cloudemu/v2/features/recorder" // want

type DNS struct{ recorder *recorder.Recorder }
