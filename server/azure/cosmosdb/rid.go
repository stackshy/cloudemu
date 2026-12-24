package cosmosdb

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"

	dbdriver "github.com/stackshy/cloudemu/v2/services/database/driver"
)

// Path segments and system properties shared by the data-plane resources.
const (
	segDBs      = "dbs"
	segOffers   = "offers"
	segSprocs   = "sprocs"
	segTriggers = "triggers"
	segUDFs     = "udfs"

	sysRID   = "_rid"
	sysSelf  = "_self"
	sysEtag  = "_etag"
	sysTS    = "_ts"
	sysCount = "_count"
)

// Rid sizes in bytes before encoding: databases and containers get 8,
// documents 16. Each rid is an independent hash of the resource's key, not
// the hierarchical form real Cosmos uses (where a container rid starts with
// its database rid), which azcosmos does not depend on.
const (
	ridResourceBytes = 8
	ridDocumentBytes = 16
)

func sha256Prefix(key string, n int) []byte {
	sum := sha256.Sum256([]byte(key))

	return sum[:n]
}

// encodeRID renders rid bytes the way Cosmos does: standard base64 with '-'
// in place of '/', so a rid is a single path segment.
func encodeRID(b []byte) string {
	return strings.ReplaceAll(base64.StdEncoding.EncodeToString(b), "/", "-")
}

// docLocation carries what a document's system properties are derived from.
type docLocation struct {
	dbKey  string // dbNS of the owning database
	table  string // qualified table name of the container
	pkAttr string
}

func newDocLocation(table string, cfg *dbdriver.TableConfig) docLocation {
	loc := docLocation{table: table, pkAttr: idAttr}
	if i := strings.LastIndexByte(table, '/'); i > 0 {
		loc.dbKey = table[:i]
	}

	if cfg != nil && cfg.PartitionKey != "" {
		loc.pkAttr = cfg.PartitionKey
	}

	return loc
}

// documentRID is the stable _rid of the document with item's identity.
func (l docLocation) documentRID(item map[string]any) string {
	id, _ := item[idAttr].(string)

	return encodeRID(sha256Prefix(l.table+"|"+fmt.Sprintf("%v", item[l.pkAttr])+"|"+id, ridDocumentBytes))
}

// selfLink is the rid-based _self of a document, as real Cosmos returns it.
func (l docLocation) selfLink(docRID string) string {
	return "dbs/" + resourceRID(l.dbKey) + "/colls/" + resourceRID(l.table) + "/docs/" + docRID + "/"
}
