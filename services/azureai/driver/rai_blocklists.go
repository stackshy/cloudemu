package driver

// RaiBlocklistConfig describes a Responsible AI custom blocklist.
type RaiBlocklistConfig struct {
	Account       string
	ResourceGroup string
	Name          string
	Description   string
	Tags          map[string]string
}

// RaiBlocklist is a Microsoft.CognitiveServices/accounts/raiBlocklists resource.
type RaiBlocklist struct {
	ID          string
	Name        string
	Description string
	Tags        map[string]string `json:",omitempty"`
	CreatedAt   string
}

// RaiBlocklistItemConfig describes an item inside a custom blocklist.
type RaiBlocklistItemConfig struct {
	Account       string
	ResourceGroup string
	Blocklist     string
	Name          string
	Pattern       string
	IsRegex       bool
	Tags          map[string]string
}

// RaiBlocklistItem is a Microsoft.CognitiveServices/accounts/raiBlocklists/raiBlocklistItems resource.
type RaiBlocklistItem struct {
	ID        string
	Name      string
	Pattern   string
	IsRegex   bool
	Tags      map[string]string `json:",omitempty"`
	CreatedAt string
}
