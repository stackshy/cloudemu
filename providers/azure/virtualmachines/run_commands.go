package virtualmachines

import (
	"context"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/services/compute/driver"
)

const runCommandSchema = "http://schema.management.azure.com/schemas/2016-11-17/runcommands.json"

// runCommandDocuments is a sample of Azure's built-in run commands.
func runCommandDocuments() []driver.RunCommandDocument {
	doc := func(id, osType, label, description string, script ...string) driver.RunCommandDocument {
		return driver.RunCommandDocument{
			Schema: runCommandSchema, ID: id, OSType: osType, Label: label, Description: description, Script: script,
		}
	}

	return []driver.RunCommandDocument{
		doc("RunShellScript", "Linux", "Run shell script", "Executes a Linux shell script", "sh"),
		doc("ifconfig", "Linux", "List network configuration", "Lists the network configuration", "ifconfig -a"),
		doc("RunPowerShellScript", "Windows", "Run PowerShell script", "Executes a PowerShell script", "powershell"),
		doc("IPConfig", "Windows", "List network configuration", "Lists the network configuration", "ipconfig /all"),
	}
}

// ListRunCommands returns the built-in run commands of a location.
func (*Mock) ListRunCommands(_ context.Context, _ string) ([]driver.RunCommandDocument, error) {
	return runCommandDocuments(), nil
}

// GetRunCommand returns one built-in run command with its script, or NotFound.
func (*Mock) GetRunCommand(_ context.Context, location, id string) (*driver.RunCommandDocument, error) {
	for _, d := range runCommandDocuments() {
		if strings.EqualFold(d.ID, id) {
			return &d, nil
		}
	}

	return nil, cerrors.Newf(cerrors.NotFound, "run command %q not found in location %q", id, location)
}
