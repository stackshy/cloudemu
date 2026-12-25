package fake

import (
	"example.com/thing/v3"
	"github.com/stackshy/cloudemu/v2"
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/providers/fake/queue"
	"github.com/stackshy/cloudemu/v2/providers/fake/store"
	"github.com/stackshy/cloudemu/v2/providers/other/shared"
	blobdriver "github.com/stackshy/cloudemu/v2/services/blob/driver"
	qdriver "github.com/stackshy/cloudemu/v2/services/queue/driver"
	"google.golang.org/api/container/v1"
)

type Provider struct {
	Store  *store.Mock
	Queue  qdriver.Queue
	Blob   blobdriver.Bucket
	Shared *shared.Mock
	Unset  *store.Mock
	Nilled *store.Mock
	Count  int
}

func New(opts ...config.Option) *Provider {
	p := &Provider{
		Store:  store.New(),
		Shared: shared.New(),
		Nilled: nil,
	}

	p.Queue = queue.New()
	p.Blob = store.NewBlob()

	return p
}
