package route53resolver

import (
	"net/http"

	"github.com/stackshy/cloudemu/v2/server/wire"
	"github.com/stackshy/cloudemu/v2/services/route53resolver/driver"
)

// listParams is the Filters/MaxResults/NextToken part every List request
// carries. Filtering and paging happen in the driver; the handler only decodes
// the fields and echoes the returned token.
type listParams struct {
	Filters []struct {
		Name   string   `json:"Name"`
		Values []string `json:"Values"`
	} `json:"Filters"`
	MaxResults *int32 `json:"MaxResults"`
	NextToken  string `json:"NextToken"`
}

func (p *listParams) options() driver.ListOptions {
	o := driver.ListOptions{MaxResults: p.MaxResults, NextToken: p.NextToken}

	for _, f := range p.Filters {
		o.Filters = append(o.Filters, driver.Filter{Name: f.Name, Values: f.Values})
	}

	return o
}

// writeList writes a List response: the items under key, plus NextToken when
// another page remains.
func writeList(w http.ResponseWriter, key string, items any, nextToken string) {
	body := map[string]any{key: items}
	if nextToken != "" {
		body["NextToken"] = nextToken
	}

	wire.WriteJSON(w, body)
}
