package driver

// RoutingPolicy is a GCP Cloud DNS routing policy of a record set
// (resourceRecordSets.routingPolicy). Exactly one of WRR, Geo and PrimaryBackup
// is set. The JSON tags follow the Cloud DNS v1 field names. Other providers
// leave it nil.
type RoutingPolicy struct {
	WRR           *WRRPolicy           `json:"wrr,omitempty"`
	Geo           *GeoPolicy           `json:"geo,omitempty"`
	PrimaryBackup *PrimaryBackupPolicy `json:"primaryBackup,omitempty"`
	HealthCheck   string               `json:"healthCheck,omitempty"`
}

// WRRPolicy splits answers between weighted items.
type WRRPolicy struct {
	Items []WRRItem `json:"items,omitempty"`
}

// WRRItem is one weighted answer set.
type WRRItem struct {
	Weight               float64               `json:"weight,omitempty"`
	Rrdatas              []string              `json:"rrdatas,omitempty"`
	HealthCheckedTargets *HealthCheckedTargets `json:"healthCheckedTargets,omitempty"`
}

// GeoPolicy answers by the location of the querying user.
type GeoPolicy struct {
	Items         []GeoItem `json:"items,omitempty"`
	EnableFencing bool      `json:"enableFencing,omitempty"`
}

// GeoItem is the answer set of one location (a Google Cloud region).
type GeoItem struct {
	Location             string                `json:"location,omitempty"`
	Rrdatas              []string              `json:"rrdatas,omitempty"`
	HealthCheckedTargets *HealthCheckedTargets `json:"healthCheckedTargets,omitempty"`
}

// PrimaryBackupPolicy serves the primary targets while healthy, else the
// geo backup targets.
type PrimaryBackupPolicy struct {
	PrimaryTargets   *HealthCheckedTargets `json:"primaryTargets,omitempty"`
	BackupGeoTargets *GeoPolicy            `json:"backupGeoTargets,omitempty"`
	TrickleTraffic   float64               `json:"trickleTraffic,omitempty"`
}

// HealthCheckedTargets are the health checked endpoints of a routing item.
type HealthCheckedTargets struct {
	InternalLoadBalancers []LoadBalancerTarget `json:"internalLoadBalancers,omitempty"`
	ExternalEndpoints     []string             `json:"externalEndpoints,omitempty"`
}

// LoadBalancerTarget identifies an internal load balancer target.
type LoadBalancerTarget struct {
	LoadBalancerType string `json:"loadBalancerType,omitempty"`
	IPAddress        string `json:"ipAddress,omitempty"`
	Port             string `json:"port,omitempty"`
	IPProtocol       string `json:"ipProtocol,omitempty"`
	NetworkURL       string `json:"networkUrl,omitempty"`
	Project          string `json:"project,omitempty"`
	Region           string `json:"region,omitempty"`
}

// Rrdatas returns every static rrdata the policy can answer with.
func (p *RoutingPolicy) Rrdatas() []string {
	var out []string

	if p.WRR != nil {
		for i := range p.WRR.Items {
			out = append(out, p.WRR.Items[i].Rrdatas...)
		}
	}

	geo := p.Geo
	if p.PrimaryBackup != nil {
		geo = p.PrimaryBackup.BackupGeoTargets
	}

	if geo != nil {
		for i := range geo.Items {
			out = append(out, geo.Items[i].Rrdatas...)
		}
	}

	return out
}

// DropEmptyTargets removes healthCheckedTargets objects that name no target.
// gcloud sends an empty one beside static rrdatas.
func (p *RoutingPolicy) DropEmptyTargets() {
	if p == nil {
		return
	}

	if p.WRR != nil {
		for i := range p.WRR.Items {
			p.WRR.Items[i].HealthCheckedTargets = p.WRR.Items[i].HealthCheckedTargets.orNil()
		}
	}

	geos := []*GeoPolicy{p.Geo}

	if pb := p.PrimaryBackup; pb != nil {
		pb.PrimaryTargets = pb.PrimaryTargets.orNil()
		geos = append(geos, pb.BackupGeoTargets)
	}

	for _, g := range geos {
		if g == nil {
			continue
		}

		for i := range g.Items {
			g.Items[i].HealthCheckedTargets = g.Items[i].HealthCheckedTargets.orNil()
		}
	}
}

func (t *HealthCheckedTargets) orNil() *HealthCheckedTargets {
	if t == nil || len(t.ExternalEndpoints) == 0 && len(t.InternalLoadBalancers) == 0 {
		return nil
	}

	return t
}
