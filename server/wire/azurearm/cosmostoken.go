package azurearm

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
)

// The types of a Cosmos DB authorization token.
const (
	CosmosMasterToken   = "master"
	CosmosResourceToken = "resource"
	CosmosEntraToken    = "aad"
)

// CosmosToken is the Authorization header of a Cosmos DB data-plane call:
// "type={type}&ver=1.0&sig={signature}", usually URL-encoded. Signature is the
// bearer token itself for the type aad.
type CosmosToken struct {
	Type      string
	Signature string
}

// ParseCosmosToken reads the Cosmos DB token of r. ok is false for any other
// Authorization header.
func ParseCosmosToken(r *http.Request) (t CosmosToken, ok bool) {
	raw := r.Header.Get("Authorization")

	// The signature is base64 with + signs, which unescaping an unencoded
	// header would turn into spaces.
	if !strings.Contains(raw, "&") {
		decoded, err := url.QueryUnescape(raw)
		if err != nil {
			return t, false
		}

		raw = decoded
	}

	for _, field := range strings.Split(raw, "&") {
		name, value, _ := strings.Cut(field, "=")

		switch strings.ToLower(name) {
		case "type":
			t.Type = strings.ToLower(value)
		case "sig":
			t.Signature = value
		}
	}

	switch t.Type {
	case CosmosMasterToken, CosmosResourceToken, CosmosEntraToken:
		return t, true
	}

	return t, false
}

// SignedWith reports whether t is the master token of a call to path, the path
// below the account, made with key, a base64 master key.
// https://learn.microsoft.com/en-us/rest/api/cosmos-db/access-control-on-cosmosdb-resources#constructkeytoken
func (t CosmosToken) SignedWith(key string, r *http.Request, path string) bool {
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return false
	}

	resourceType, link := cosmosResource(path)
	toSign := strings.ToLower(r.Method) + "\n" + resourceType + "\n" + link + "\n" +
		strings.ToLower(r.Header.Get("X-Ms-Date")) + "\n" + strings.ToLower(r.Header.Get("Date")) + "\n"

	mac := hmac.New(sha256.New, raw)
	_, _ = mac.Write([]byte(toSign))

	return hmac.Equal([]byte(base64.StdEncoding.EncodeToString(mac.Sum(nil))), []byte(t.Signature))
}

// cosmosResource returns the resource type and the link a master token signs:
// of a feed /dbs/{db}/colls the type colls and the link of the database, of
// an item /dbs/{db} the type dbs and its own link. The link of an offer is its
// id in lower case.
func cosmosResource(path string) (resourceType, link string) {
	path = strings.Trim(path, "/")
	if path == "" {
		return "", ""
	}

	segs := strings.Split(path, "/")
	last := len(segs) - 1

	if len(segs)%2 == 1 {
		return strings.ToLower(segs[last]), strings.Join(segs[:last], "/")
	}

	if resourceType = strings.ToLower(segs[last-1]); resourceType == "offers" {
		return resourceType, strings.ToLower(segs[last])
	}

	return resourceType, path
}
