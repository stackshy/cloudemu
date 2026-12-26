package kubernetes

import (
	"github.com/stackshy/cloudemu/v2/config"
	"github.com/stackshy/cloudemu/v2/internal/snapshot"
)

// Targets holds the snapshot services of the Kubernetes provider, tagged like
// the services of a cloud. Every cloud registers its clusters in the one data
// plane and advertises the one CA, so they are saved here and not with a cloud.
type Targets struct {
	DataPlane *APIServer `snapshot:"dataplane"`
	PKI       *PKI       `snapshot:"pki"`
}

// NewTargets builds the Kubernetes provider: the CA, and the data plane when
// dataPlane is set.
func NewTargets(dataPlane bool, opts ...config.Option) Targets {
	t := Targets{PKI: NewPKI(opts...)}
	if dataPlane {
		t.DataPlane = NewAPIServer(opts...)
	}

	return t
}

// Services returns the snapshot services. DataPlane is nil when the data plane
// is off; the clusters still advertise the CA then, so it is saved alone.
func (t Targets) Services() (snapshot.Services, error) {
	var provider any = t
	if t.DataPlane == nil {
		provider = struct {
			PKI *PKI `snapshot:"pki"`
		}{t.PKI}
	}

	_, services, err := snapshot.Discover(provider)

	return services, err
}
