// archguard:path cmd/cloudemu/sample.go
package main

import (
	awsprov "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
)

func raw(p *awsprov.Provider) *s3.Mock { return p.S3.Mock } // want

// Constructors are checked in server/** only.
func build() *s3.Mock { return s3.New(nil) }
