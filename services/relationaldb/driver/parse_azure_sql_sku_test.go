package driver

import "testing"

func TestParseAzureSQLSKU(t *testing.T) {
	tests := []struct {
		name         string
		sku          string
		wantTier     string
		wantFamily   string
		wantCapacity int
	}{
		{name: "vcore general purpose", sku: "GP_Gen5_2", wantTier: "GeneralPurpose", wantFamily: "Gen5", wantCapacity: 2},
		{name: "vcore general purpose larger", sku: "GP_Gen5_8", wantTier: "GeneralPurpose", wantFamily: "Gen5", wantCapacity: 8},
		{name: "vcore serverless", sku: "GP_S_Gen5_2", wantTier: "GeneralPurpose", wantFamily: "Gen5", wantCapacity: 2},
		{name: "vcore business critical", sku: "BC_Gen5_4", wantTier: "BusinessCritical", wantFamily: "Gen5", wantCapacity: 4},
		{name: "vcore business critical M series", sku: "BC_M_8", wantTier: "BusinessCritical", wantFamily: "M", wantCapacity: 8},
		{name: "vcore hyperscale", sku: "HS_Gen5_2", wantTier: "Hyperscale", wantFamily: "Gen5", wantCapacity: 2},
		{name: "vcore hyperscale 8IM", sku: "HS_8IM_24", wantTier: "Hyperscale", wantFamily: "8IM", wantCapacity: 24},
		{name: "vcore hyperscale PRMS", sku: "HS_PRMS_2", wantTier: "Hyperscale", wantFamily: "PRMS", wantCapacity: 2},
		{name: "vcore hyperscale MOPRMS", sku: "HS_MOPRMS_2", wantTier: "Hyperscale", wantFamily: "MOPRMS", wantCapacity: 2},
		{name: "vcore fsv2 family", sku: "GP_Fsv2_8", wantTier: "GeneralPurpose", wantFamily: "Fsv2", wantCapacity: 8},
		{name: "split vcore sku no capacity", sku: "GP_Gen5", wantTier: "GeneralPurpose", wantFamily: "Gen5"},
		{name: "split serverless vcore sku", sku: "GP_S_Gen5", wantTier: "GeneralPurpose", wantFamily: "Gen5"},
		{name: "split hyperscale PRMS", sku: "HS_PRMS", wantTier: "Hyperscale", wantFamily: "PRMS"},
		{name: "split hyperscale MOPRMS", sku: "HS_MOPRMS", wantTier: "Hyperscale", wantFamily: "MOPRMS"},
		{name: "dtu standard S0", sku: "S0", wantTier: "Standard"},
		{name: "dtu standard S3", sku: "S3", wantTier: "Standard"},
		{name: "dtu standard S9", sku: "S9", wantTier: "Standard"},
		{name: "dtu standard S12", sku: "S12", wantTier: "Standard"},
		{name: "dtu exact standard", sku: "Standard", wantTier: "Standard"},
		{name: "dtu premium P2", sku: "P2", wantTier: "Premium"},
		{name: "dtu premium P11", sku: "P11", wantTier: "Premium"},
		{name: "dtu premium P15", sku: "P15", wantTier: "Premium"},
		{name: "dtu exact premium", sku: "Premium", wantTier: "Premium"},
		{name: "dtu basic", sku: "Basic", wantTier: "Basic"},
		{name: "dtu invalid standard gap", sku: "S5"},
		{name: "dtu invalid premium gap", sku: "P3"},
		{name: "empty", sku: ""},
		{name: "unrecognized pool sku", sku: "StandardPool"},
		{name: "bare vcore prefix", sku: "GP", wantTier: "GeneralPurpose"},
		{name: "lowercase vcore", sku: "gp_gen5_2", wantTier: "GeneralPurpose", wantFamily: "Gen5", wantCapacity: 2},
		{name: "lowercase dtu", sku: "s0", wantTier: "Standard"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tier, family, capacity := ParseAzureSQLSKU(tc.sku)

			if tier != tc.wantTier {
				t.Errorf("tier = %q, want %q", tier, tc.wantTier)
			}

			if family != tc.wantFamily {
				t.Errorf("family = %q, want %q", family, tc.wantFamily)
			}

			if capacity != tc.wantCapacity {
				t.Errorf("capacity = %d, want %d", capacity, tc.wantCapacity)
			}
		})
	}
}
