package virtualmachines

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	computedriver "github.com/stackshy/cloudemu/v2/services/compute/driver"
)

type runCommandJSON struct {
	Schema      string   `json:"$schema"`
	ID          string   `json:"id"`
	OSType      string   `json:"osType"`
	Label       string   `json:"label"`
	Description string   `json:"description"`
	Script      []string `json:"script,omitempty"`
}

// runCommandMaxDepth is the deepest run command route: {l}/runCommands/{id}.
const runCommandMaxDepth = 3

type runCommandList struct {
	Value []runCommandJSON `json:"value"`
}

// serveRunCommands answers GET locations/{l}/runCommands[/{id}]. Only the
// answer for one command carries its script.
func (h *Handler) serveRunCommands(w http.ResponseWriter, r *http.Request, rp *azurearm.ResourcePath) {
	if azurearm.TooDeep(w, r, rp, runCommandMaxDepth) {
		return
	}

	commands, ok := h.compute.(computedriver.AzureRunCommands)
	if !ok || r.Method != http.MethodGet {
		writeNotImplemented(w, r.Method+" "+r.URL.Path)
		return
	}

	if rp.SubResourceName != "" {
		d, err := commands.GetRunCommand(r.Context(), rp.ResourceName, rp.SubResourceName)
		if err != nil {
			azurearm.WriteCErr(w, err)
			return
		}

		azurearm.WriteJSON(w, http.StatusOK, toRunCommandJSON(d, d.Script))

		return
	}

	docs, err := commands.ListRunCommands(r.Context(), rp.ResourceName)
	if err != nil {
		azurearm.WriteCErr(w, err)
		return
	}

	out := runCommandList{Value: make([]runCommandJSON, 0, len(docs))}
	for i := range docs {
		out.Value = append(out.Value, toRunCommandJSON(&docs[i], nil))
	}

	azurearm.WriteJSON(w, http.StatusOK, out)
}

func toRunCommandJSON(d *computedriver.RunCommandDocument, script []string) runCommandJSON {
	return runCommandJSON{
		Schema: d.Schema, ID: d.ID, OSType: d.OSType, Label: d.Label, Description: d.Description, Script: script,
	}
}
