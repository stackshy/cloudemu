package driver

// FederatedCredential is a federated identity credential stored under a
// user-assigned identity.
type FederatedCredential struct {
	Subscription  string   `json:"subscription"`
	ResourceGroup string   `json:"resourceGroup"`
	Identity      string   `json:"identity"`
	Name          string   `json:"name"`
	Issuer        string   `json:"issuer"`
	Subject       string   `json:"subject"`
	Audiences     []string `json:"audiences"`
}

// FICInput carries the writable properties of a credential.
type FICInput struct {
	Issuer    string
	Subject   string
	Audiences []string
}
