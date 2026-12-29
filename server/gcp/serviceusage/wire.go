package serviceusage

import "github.com/stackshy/cloudemu/v2/services/serviceusage/driver"

// serviceJSON is a Service resource. Its config holds only the name and title.
type serviceJSON struct {
	Name   string     `json:"name"`
	Parent string     `json:"parent"`
	Config configJSON `json:"config"`
	State  string     `json:"state"`
}

type configJSON struct {
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
}

// servicesJSON answers list, batchGet and a finished batchEnable.
type servicesJSON struct {
	Services      []serviceJSON `json:"services,omitempty"`
	NextPageToken string        `json:"nextPageToken,omitempty"`
}

func toService(s *driver.Service) serviceJSON {
	parent := "projects/" + s.Project

	return serviceJSON{
		Name: parent + "/services/" + s.Name, Parent: parent,
		Config: configJSON{Name: s.Name, Title: s.Title}, State: s.State,
	}
}

func toServices(in []driver.Service) []serviceJSON {
	out := make([]serviceJSON, 0, len(in))
	for i := range in {
		out = append(out, toService(&in[i]))
	}

	return out
}
