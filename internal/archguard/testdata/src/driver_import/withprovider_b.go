// archguard:path server/gcp/withprovider/mock.go
package withprovider

import gcs "github.com/stackshy/cloudemu/v2/providers/gcp/gcs"

var _ = gcs.New
