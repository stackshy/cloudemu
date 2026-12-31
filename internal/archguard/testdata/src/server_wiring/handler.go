// archguard:path server/aws/sample/handler.go
package sample

import (
	awsprov "github.com/stackshy/cloudemu/v2/providers/aws"
	"github.com/stackshy/cloudemu/v2/providers/aws/s3"
	"github.com/stackshy/cloudemu/v2/services/storage/driver"
)

type handler struct {
	store *s3.Mock
	b     driver.Bucket
}

func build(p *awsprov.Provider) *handler {
	return &handler{
		store: p.S3.Mock, // want
		b:     p.S3,
	}
}

func fallback() *handler {
	return &handler{store: s3.New(nil)} // want
}

func names() *s3.NameReservation { return s3.NewNameReservation() } // want

func list(b driver.Bucket) { _ = driver.ListOptions{} }
