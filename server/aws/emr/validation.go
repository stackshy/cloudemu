package emr

import "github.com/stackshy/cloudemu/v2/services/emr/driver"

func validationErrorf(message string) error { return &driver.ValidationError{Message: message} }
