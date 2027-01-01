package emr

import "github.com/stackshy/cloudemu/v2/services/emr/driver"

var _ driver.EMR = (*Mock)(nil)
