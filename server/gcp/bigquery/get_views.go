package bigquery

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/services/bigquery/driver"
)

// Values of the datasetView parameter of datasets.get. FULL is the default.
const (
	datasetViewUnspecified = "DATASET_VIEW_UNSPECIFIED"
	datasetViewMetadata    = "METADATA"
	datasetViewACL         = "ACL"
	datasetViewFull        = "FULL"
)

// Values of the view parameter of tables.get. STORAGE_STATS is the default, and
// FULL returns the same fields.
const (
	tableViewUnspecified  = "TABLE_METADATA_VIEW_UNSPECIFIED"
	tableViewBasic        = "BASIC"
	tableViewStorageStats = "STORAGE_STATS"
	tableViewFull         = "FULL"
)

// datasetInView renders the part of a dataset that view selects: METADATA leaves
// out the access list, ACL leaves out everything but the access list and the
// fields that identify the dataset. On an unknown view it writes a 400 and
// returns ok=false.
func datasetInView(w http.ResponseWriter, host, view string, ds *driver.Dataset) (out wireDataset, ok bool) {
	out = datasetToWire(host, ds)

	switch view {
	case "", datasetViewUnspecified, datasetViewFull:
	case datasetViewMetadata:
		out.Access = nil
	case datasetViewACL:
		out = wireDataset{
			Kind:             out.Kind,
			Etag:             out.Etag,
			ID:               out.ID,
			SelfLink:         out.SelfLink,
			DatasetReference: out.DatasetReference,
			Access:           out.Access,
		}
	default:
		writeInvalidValue(w, "datasetView", view)
		return wireDataset{}, false
	}

	return out, true
}

// tableInView renders the part of a table that view selects: BASIC leaves out
// the storage statistics. On an unknown view it writes a 400 and returns
// ok=false.
func tableInView(w http.ResponseWriter, host, view string, tbl *driver.Table) (out wireTable, ok bool) {
	out = tableToWire(host, tbl)

	switch view {
	case "", tableViewUnspecified, tableViewStorageStats, tableViewFull:
	case tableViewBasic:
		out.NumRows, out.NumBytes, out.LastModifiedTime = "", "", ""
	default:
		writeInvalidValue(w, "view", view)
		return wireTable{}, false
	}

	return out, true
}
