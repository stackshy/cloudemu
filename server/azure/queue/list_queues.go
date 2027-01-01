package queue

import (
	"encoding/base64"
	"net/http"
	"sort"
	"strconv"
	"strings"

	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
)

// maxListQueuesResults is the List Queues maxresults ceiling (and default).
const maxListQueuesResults = 5000

// listQueues handles GET /?comp=list: the account's queues in name order,
// filtered by prefix, paged by maxresults with an opaque NextMarker, and
// carrying each queue's metadata for include=metadata. See
// https://learn.microsoft.com/en-us/rest/api/storageservices/list-queues1.
func (h *Handler) listQueues(w http.ResponseWriter, r *http.Request, account string) {
	q := r.URL.Query()
	prefix := q.Get("prefix")

	maxResults, ok := parseListMaxResults(w, q.Get("maxresults"))
	if !ok {
		return
	}

	queues, err := h.mq.ListQueues(r.Context(), "")
	if err != nil {
		writeErr(w, err)
		return
	}

	type listed struct{ name, url string }

	var all []listed

	for _, qi := range queues {
		if name, in := inAccount(qi.Name, account); in && strings.HasPrefix(name, prefix) {
			all = append(all, listed{name: name, url: qi.URL})
		}
	}

	sort.Slice(all, func(i, j int) bool { return all[i].name < all[j].name })

	start := markerName(q.Get("marker"))
	i := sort.Search(len(all), func(i int) bool { return all[i].name >= start })

	out := listQueuesResult{
		ServiceEndpoint: serviceEndpoint(r), Prefix: prefix, Marker: q.Get("marker"), MaxResults: maxResults,
	}

	if q.Get("maxresults") == "" {
		out.MaxResults = 0
	}

	includeMetadata := strings.Contains(q.Get("include"), compMetadata)

	for ; i < len(all) && len(out.Queues.Queues) < maxResults; i++ {
		out.Queues.Queues = append(out.Queues.Queues, h.listedQueue(r, all[i].name, all[i].url, includeMetadata))
	}

	if i < len(all) {
		out.NextMarker = "/" + h.accountLabel(account) + "/" + all[i].name
	}

	writeXML(w, http.StatusOK, out)
}

func (h *Handler) listedQueue(r *http.Request, name, url string, includeMetadata bool) queueXML {
	qx := queueXML{Name: name}

	if !includeMetadata {
		return qx
	}

	svc, ok := h.mq.(mqdriver.AzureQueueStorage)
	if !ok {
		return qx
	}

	meta, err := svc.GetQueueMetadata(r.Context(), url)
	if err == nil && len(meta.Metadata) > 0 {
		qx.Metadata = &metadataXML{Items: meta.Metadata}
	}

	return qx
}

// parseListMaxResults reads List Queues maxresults: absent means the 5000
// ceiling; a value outside 1-5000 is 400 OutOfRangeQueryParameterValue.
func parseListMaxResults(w http.ResponseWriter, raw string) (int, bool) {
	if raw == "" {
		return maxListQueuesResults, true
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > maxListQueuesResults {
		writeQueryParameterRangeError(w, "maxresults", raw, 1, maxListQueuesResults)
		return 0, false
	}

	return n, true
}

// markerName reads the queue name out of a NextMarker ("/{account}/{queue}").
func markerName(marker string) string {
	if i := strings.LastIndexByte(marker, '/'); i >= 0 {
		return marker[i+1:]
	}

	return marker
}

// accountLabel names the account in a NextMarker.
func (h *Handler) accountLabel(account string) string {
	if accounts, ok := h.mq.(mqdriver.AzureQueueAccounts); ok {
		return accounts.AccountName(account)
	}

	return account
}

// serviceEndpoint is the queue service URL the request was addressed to.
func serviceEndpoint(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}

	return scheme + "://" + r.Host + "/"
}

// encodePopReceipt renders a driver receipt handle as the opaque base64 pop
// receipt Queue Storage returns; decodePopReceipt reverses it. A value that
// is not valid base64 passes through unchanged, so it simply fails to match.
func encodePopReceipt(handle string) string {
	return base64.StdEncoding.EncodeToString([]byte(handle))
}

func decodePopReceipt(receipt string) string {
	b, err := base64.StdEncoding.DecodeString(receipt)
	if err != nil {
		return receipt
	}

	return string(b)
}
