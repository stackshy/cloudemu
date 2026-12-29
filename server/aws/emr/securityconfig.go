package emr

import (
	"context"
	"net/http"
)

// createSecurityConfigurationInput mirrors the SDK CreateSecurityConfigurationInput.
type createSecurityConfigurationInput struct {
	Name                  *string `json:"Name"`
	SecurityConfiguration *string `json:"SecurityConfiguration"`
}

// createSecurityConfigurationOutput mirrors the SDK CreateSecurityConfigurationOutput.
type createSecurityConfigurationOutput struct {
	Name             string   `json:"Name"`
	CreationDateTime *float64 `json:"CreationDateTime"`
}

// describeSecurityConfigurationInput mirrors the SDK DescribeSecurityConfigurationInput.
type describeSecurityConfigurationInput struct {
	Name *string `json:"Name"`
}

// describeSecurityConfigurationOutput mirrors the SDK DescribeSecurityConfigurationOutput.
type describeSecurityConfigurationOutput struct {
	Name                  string   `json:"Name"`
	SecurityConfiguration string   `json:"SecurityConfiguration"`
	CreationDateTime      *float64 `json:"CreationDateTime"`
}

// deleteSecurityConfigurationInput mirrors the SDK DeleteSecurityConfigurationInput.
type deleteSecurityConfigurationInput struct {
	Name *string `json:"Name"`
}

// listSecurityConfigurationsOutput mirrors the SDK ListSecurityConfigurationsOutput.
type listSecurityConfigurationsOutput struct {
	SecurityConfigurations []securityConfigurationSummaryResponse `json:"SecurityConfigurations"`
	Marker                 string                                 `json:"Marker,omitempty"`
}

// createSecurityConfiguration handles CreateSecurityConfiguration.
func (h *Handler) createSecurityConfiguration(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *createSecurityConfigurationInput) (any, error) {
		created, err := h.store.CreateSecurityConfiguration(ctx, deref(in.Name), deref(in.SecurityConfiguration))
		if err != nil {
			return nil, err
		}

		return createSecurityConfigurationOutput{Name: deref(in.Name), CreationDateTime: epoch(created)}, nil
	})
}

// describeSecurityConfiguration handles DescribeSecurityConfiguration.
func (h *Handler) describeSecurityConfiguration(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *describeSecurityConfigurationInput) (any, error) {
		sc, err := h.store.DescribeSecurityConfiguration(ctx, deref(in.Name))
		if err != nil {
			return nil, err
		}

		return describeSecurityConfigurationOutput{
			Name:                  sc.Name,
			SecurityConfiguration: sc.Config,
			CreationDateTime:      epoch(sc.Created),
		}, nil
	})
}

// deleteSecurityConfiguration handles DeleteSecurityConfiguration.
func (h *Handler) deleteSecurityConfiguration(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *deleteSecurityConfigurationInput) (any, error) {
		if err := h.store.DeleteSecurityConfiguration(ctx, deref(in.Name)); err != nil {
			return nil, err
		}

		return struct{}{}, nil
	})
}

// listSecurityConfigurations handles ListSecurityConfigurations.
func (h *Handler) listSecurityConfigurations(w http.ResponseWriter, r *http.Request) {
	dispatch(h, w, r, func(h *Handler, ctx context.Context, in *markerInput) (any, error) {
		configs, err := h.store.ListSecurityConfigurations(ctx)
		if err != nil {
			return nil, err
		}

		items, marker, err := page(configs, in.Marker, listOrder,
			func(sc securityConfigurationSummaryWire) string { return sc.Name })
		if err != nil {
			return nil, err
		}

		return listSecurityConfigurationsOutput{SecurityConfigurations: securityViews(items), Marker: marker}, nil
	})
}
