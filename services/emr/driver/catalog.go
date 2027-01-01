package driver

// ReleaseLabelFilter models ReleaseLabelFilter: a label prefix ("emr-5") and an
// application with an optional version ("spark@2.1.0"). It also carries the page:
// at most MaxResults labels, 1 to 100 and 100 when nil, after NextToken.
type ReleaseLabelFilter struct {
	Prefix      string
	Application string
	MaxResults  *int32
	NextToken   string
}

// SupportedInstanceType models SupportedInstanceType.
type SupportedInstanceType struct {
	Type                  string  `json:"Type"`
	MemoryGB              float32 `json:"MemoryGB"`
	StorageGB             int32   `json:"StorageGB"`
	VCPU                  int32   `json:"VCPU"`
	Is64BitsOnly          bool    `json:"Is64BitsOnly"`
	InstanceFamilyID      string  `json:"InstanceFamilyId"`
	EbsOptimizedAvailable bool    `json:"EbsOptimizedAvailable"`
	EbsOptimizedByDefault bool    `json:"EbsOptimizedByDefault"`
	NumberOfDisks         int32   `json:"NumberOfDisks"`
	EbsStorageOnly        bool    `json:"EbsStorageOnly"`
	Architecture          string  `json:"Architecture"`
}
