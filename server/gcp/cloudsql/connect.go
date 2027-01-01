package cloudsql

import (
	"net/http"

	rdsdriver "github.com/stackshy/cloudemu/v2/services/relationaldb/driver"
)

type connectSettings struct {
	Kind            string      `json:"kind"`
	ServerCaCert    *sslCert    `json:"serverCaCert,omitempty"`
	IPAddresses     []ipMapping `json:"ipAddresses,omitempty"`
	Region          string      `json:"region,omitempty"`
	DatabaseVersion string      `json:"databaseVersion,omitempty"`
	BackendType     string      `json:"backendType,omitempty"`
	PscEnabled      bool        `json:"pscEnabled"`
}

type serverCasList struct {
	Kind          string    `json:"kind"`
	ActiveVersion string    `json:"activeVersion,omitempty"`
	Certs         []sslCert `json:"certs"`
}

// describeOne fetches the instance named by the path, writing 404 when absent.
func (h *Handler) describeOne(w http.ResponseWriter, r *http.Request, p *sqlPath) *rdsdriver.Instance {
	insts, err := h.db.DescribeInstances(r.Context(), []string{p.name})
	if err != nil {
		writeInstanceErr(w, err)
		return nil
	}

	return &insts[0]
}

// getConnectSettings serves GET instances/{i}/connectSettings, the endpoint the
// Cloud SQL connectors call to learn how to reach an instance.
func (h *Handler) getConnectSettings(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	inst := h.describeOne(w, r, p)
	if inst == nil {
		return
	}

	si := toSQLInstance(inst, p.project)

	writeJSON(w, http.StatusOK, connectSettings{
		Kind:            "sql#connectSettings",
		ServerCaCert:    si.ServerCaCert,
		IPAddresses:     si.IPAddresses,
		Region:          si.Region,
		DatabaseVersion: si.DatabaseVersion,
		BackendType:     si.BackendType,
	})
}

const kindServerCasList = "sql#instancesListServerCas"

// listServerCas serves GET instances/{i}/listServerCas with the single active CA.
func (h *Handler) listServerCas(w http.ResponseWriter, r *http.Request, p *sqlPath) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w)
		return
	}

	inst := h.describeOne(w, r, p)
	if inst == nil {
		return
	}

	ca := toWireServerCaCert(inst.ServerCaCert)
	if ca == nil {
		writeJSON(w, http.StatusOK, serverCasList{
			Kind:  kindServerCasList,
			Certs: []sslCert{},
		})

		return
	}

	writeJSON(w, http.StatusOK, serverCasList{
		Kind:          kindServerCasList,
		ActiveVersion: ca.Sha1Fingerprint,
		Certs:         []sslCert{*ca},
	})
}
