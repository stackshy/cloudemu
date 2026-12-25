// archguard:path server/aws/withdriver/handler.go
package withdriver

import storagedriver "github.com/stackshy/cloudemu/v2/services/storage/driver"

var _ storagedriver.Bucket
