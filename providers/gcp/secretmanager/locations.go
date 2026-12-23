package secretmanager

import (
	"context"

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
