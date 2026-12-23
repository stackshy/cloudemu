package applicationgateway

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	agdriver "github.com/stackshy/cloudemu/v2/services/applicationgateway/driver"
)

// Gateway actions ApplicationGatewaysClient posts to.
const (
	actionStop          = "stop"
	actionStart         = "start"
	actionBackendHealth = "backendhealth"
	healthUnknown       = "Unknown"
	healthDown          = "Down"

	collBackendAddressPools = "backendAddressPools"
	collBackendHTTPSettings = "backendHttpSettingsCollection"
)

// idRef is an ARM {"id": ...} reference.
type idRef struct {
	ID string `json:"id"`
}

type backendHealthServer struct {
	Address string `json:"address"`
	Health  string `json:"health"`
}

type backendHealthSettings struct {
	BackendHTTPSettings idRef                 `json:"backendHttpSettings"`
	Servers             []backendHealthServer `json:"servers"`
}

type backendHealthPool struct {
	BackendAddressPool            idRef                   `json:"backendAddressPool"`
	BackendHTTPSettingsCollection []backendHealthSettings `json:"backendHttpSettingsCollection"`
}

type backendHealthResult struct {
	BackendAddressPools []backendHealthPool `json:"backendAddressPools"`
}

// serveAction handles POST .../applicationGateways/{name}/{stop|start|backendhealth}.
// stop and start (BeginStop/BeginStart) answer 200 once the gateway's
// operationalState changed; backendhealth answers the health of every backend
// address of every pool, per HTTP settings item.
func (h *Handler) serveAction(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	switch strings.ToLower(rp.SubResource) {
	case actionStop:
		h.setOperationalState(w, r, rp, agdriver.AppGatewayStopped)
	case actionStart:
		h.setOperationalState(w, r, rp, agdriver.AppGatewayRunning)
	case actionBackendHealth:
		h.backendHealth(w, r, rp)
	default:
		writeMethodNotAllowed(w)
	}
}

func (h *Handler) setOperationalState(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath, state string) {
	if _, err := h.gw.SetAzureApplicationGatewayOperationalState(r.Context(), rp.ResourceGroup, rp.ResourceName, state); err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// backendHealth reports each backend address as Unknown while the gateway
// runs (cloudemu sends no probes) and Down once it is stopped.
func (h *Handler) backendHealth(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	gw, err := h.gw.GetAzureApplicationGateway(r.Context(), rp.ResourceGroup, rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	health := healthUnknown
	if gw.OperationalState == agdriver.AppGatewayStopped {
		health = healthDown
	}

	gwID := azurearm.BuildResourceID(rp.Subscription, rp.ResourceGroup, providerName, typeAppGws, rp.ResourceName)
	out := backendHealthResult{BackendAddressPools: []backendHealthPool{}}

	for _, pool := range gw.Collections[collBackendAddressPools] {
		entry := backendHealthPool{
			BackendAddressPool:            idRef{ID: gwID + "/" + collBackendAddressPools + "/" + pool.Name},
			BackendHTTPSettingsCollection: []backendHealthSettings{},
		}

		servers := poolServers(pool.Properties, health)

		for _, settings := range gw.Collections[collBackendHTTPSettings] {
			entry.BackendHTTPSettingsCollection = append(entry.BackendHTTPSettingsCollection, backendHealthSettings{
				BackendHTTPSettings: idRef{ID: gwID + "/" + collBackendHTTPSettings + "/" + settings.Name},
				Servers:             servers,
			})
		}

		out.BackendAddressPools = append(out.BackendAddressPools, entry)
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

// poolServers lists the fqdn or ipAddress of every backendAddresses entry of
// a pool's properties.
func poolServers(props map[string]any, health string) []backendHealthServer {
	out := []backendHealthServer{}

	addrs, _ := props["backendAddresses"].([]any)
	for _, a := range addrs {
		obj, _ := a.(map[string]any)

		addr, _ := obj["ipAddress"].(string)
		if fqdn, ok := obj["fqdn"].(string); ok && fqdn != "" {
			addr = fqdn
		}

		if addr != "" {
			out = append(out, backendHealthServer{Address: addr, Health: health})
		}
	}

	return out
}
