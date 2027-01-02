package disks

// ARM JSON shapes for Microsoft.Compute/disks. Modeled on the real schema
// (https://learn.microsoft.com/en-us/rest/api/compute/disks) trimmed to the
// fields our mock exercises.

type diskRequest struct {
	Location string   `json:"location"`
	SKU      *diskSKU `json:"sku,omitempty"`
	// Zones is the (single-element) availability-zone list a zonal managed disk
	// is pinned to. Like location it is a TOP-LEVEL Disk field, not a property,
	// so the properties-only echo overlay never preserves it; the handler must
	// round-trip it explicitly or azurerm_managed_disk's zone drifts every plan.
	Zones      []string          `json:"zones,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties diskRequestProps  `json:"properties"`
}

type diskRequestProps struct {
	CreationData      *creationData `json:"creationData,omitempty"`
	DiskSizeGB        int           `json:"diskSizeGB,omitempty"`
	DiskIOPSReadWrite int           `json:"diskIOPSReadWrite"`
	DiskMBpsReadWrite int           `json:"diskMBpsReadWrite"`
	Tier              string        `json:"tier"`
}

// diskUpdateRequest is the PATCH body (armcompute.DiskUpdate). Every field is
// optional; pointers and a nil map distinguish "omitted" from a zero value, so
// an omitted field leaves the disk unchanged while "tags":{} clears the tags.
type diskUpdateRequest struct {
	SKU        *diskSKU                `json:"sku"`
	Tags       map[string]string       `json:"tags"`
	Properties *diskUpdateRequestProps `json:"properties"`
}

type diskUpdateRequestProps struct {
	DiskSizeGB        *int    `json:"diskSizeGB"`
	DiskIOPSReadWrite *int    `json:"diskIOPSReadWrite"`
	DiskMBpsReadWrite *int    `json:"diskMBpsReadWrite"`
	Tier              *string `json:"tier"`
}

type creationData struct {
	CreateOption     string `json:"createOption,omitempty"`
	SourceURI        string `json:"sourceUri,omitempty"`
	SourceResourceID string `json:"sourceResourceId,omitempty"`
}

type diskSKU struct {
	Name string `json:"name,omitempty"`
	Tier string `json:"tier,omitempty"`
}

type diskResponse struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	Location string   `json:"location"`
	SKU      *diskSKU `json:"sku,omitempty"`
	// Zones echoes the disk's availability zone (a top-level Disk field). Empty
	// for a regional (non-zonal) disk; a zonal disk carries a single entry.
	Zones []string `json:"zones,omitempty"`
	// ManagedBy is the ARM resource ID of the VM the disk is attached to
	// (armcompute.Disk.ManagedBy is a top-level, read-only field, not under
	// properties). Empty when the disk is unattached.
	ManagedBy  string            `json:"managedBy,omitempty"`
	Tags       map[string]string `json:"tags,omitempty"`
	Properties diskResponseProps `json:"properties"`
}

type diskResponseProps struct {
	ProvisioningState string        `json:"provisioningState"`
	DiskSizeGB        int           `json:"diskSizeGB"`
	DiskState         string        `json:"diskState"`
	CreationData      *creationData `json:"creationData,omitempty"`
	DiskIOPSReadWrite int           `json:"diskIOPSReadWrite,omitempty"`
	DiskMBpsReadWrite int           `json:"diskMBpsReadWrite,omitempty"`
	// Tier is null on a disk without one: left out, the tier a PUT repeats from
	// before a change of the sku would be echoed back as if it were stored.
	Tier        *string `json:"tier"`
	TimeCreated string  `json:"timeCreated,omitempty"`
	UniqueID    string  `json:"uniqueId,omitempty"`
}

type diskListResponse struct {
	Value []diskResponse `json:"value"`
}

// grantAccessData is the request body for POST .../disks/{name}/beginGetAccess
// (armcompute.GrantAccessData): the requested access level and the SAS lifetime.
type grantAccessData struct {
	Access            string `json:"access,omitempty"`
	DurationInSeconds int    `json:"durationInSeconds,omitempty"`
	FileFormat        string `json:"fileFormat,omitempty"`
}

// accessURIResponse is the 200 body for beginGetAccess (armcompute.AccessURI):
// the SAS URI a client exports/imports the disk contents through.
type accessURIResponse struct {
	AccessSAS string `json:"accessSAS"`
}
