package secretmanager

import (
	"context"

	"github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/secretfilter"
	"github.com/stackshy/cloudemu/v2/services/secrets/driver"
)

// ListSecretLocations returns the regions offering regional secrets.
func (*Mock) ListSecretLocations(context.Context) ([]driver.GCPLocation, error) {
	return []driver.GCPLocation{
		{ID: "asia-east1", DisplayName: "Taiwan"},
		{ID: "asia-northeast1", DisplayName: "Tokyo"},
		{ID: "asia-south1", DisplayName: "Mumbai"},
		{ID: "asia-southeast1", DisplayName: "Singapore"},
		{ID: "australia-southeast1", DisplayName: "Sydney"},
		{ID: "europe-west1", DisplayName: "Belgium"},
		{ID: "europe-west2", DisplayName: "London"},
		{ID: "europe-west3", DisplayName: "Frankfurt"},
		{ID: "europe-west4", DisplayName: "Netherlands"},
		{ID: "me-central2", DisplayName: "Dammam"},
		{ID: "northamerica-northeast1", DisplayName: "Montréal"},
		{ID: "southamerica-east1", DisplayName: "São Paulo"},
		{ID: "us-central1", DisplayName: "Iowa"},
		{ID: "us-east1", DisplayName: "South Carolina"},
		{ID: "us-east4", DisplayName: "Northern Virginia"},
		{ID: "us-west1", DisplayName: "Oregon"},
	}, nil
}

// GetSecretLocation returns one of the locations.
func (m *Mock) GetSecretLocation(ctx context.Context, id string) (*driver.GCPLocation, error) {
	all, err := m.ListSecretLocations(ctx)
	if err != nil {
		return nil, err
	}

	for i := range all {
		if all[i].ID == id {
			return &all[i], nil
		}
	}

	return nil, errors.New(errors.NotFound, "location "+id+" not found")
}

// locationName is the filterable resource name field of a location.
const locationName = "name"

// ListSecretLocationsFiltered matches the public fields of each location.
func (m *Mock) ListSecretLocationsFiltered(ctx context.Context, filter string) ([]driver.GCPLocation, error) {
	match, err := secretfilter.Compile(filter)
	if err != nil {
		return nil, errors.NewReason(errors.InvalidArgument, "invalidArgument", "invalid filter: "+filter)
	}

	all, err := m.ListSecretLocations(ctx)
	if err != nil {
		return nil, err
	}

	project, _ := splitScope(m.project(ctx))
	out := make([]driver.GCPLocation, 0, len(all))

	for _, l := range all {
		if match(map[string]any{
			locationName:  "projects/" + project + "/locations/" + l.ID,
			"locationId":  l.ID,
			"displayName": l.DisplayName,
		}) {
			out = append(out, l)
		}
	}

	return out, nil
}
