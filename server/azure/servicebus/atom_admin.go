package servicebus

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/server/wire/azurearm"
	mqdriver "github.com/stackshy/cloudemu/v2/services/messagequeue/driver"
	"github.com/stackshy/cloudemu/v2/services/scope"
)

const (
	atomResourcesQueues   = "$Resources/Queues"
	atomResourcesTopics   = "$Resources/Topics"
	atomNamespaceInfoPath = "$namespaceinfo"

	atomKindRoot         = "root"
	atomKindNamespace    = "namespace"
	atomKindEntity       = "entity"
	atomKindSubscription = "subscription"
	atomKindRule         = "rule"
	atomKindQueue        = "queue"
	atomKindTopic        = "topic"
	atomTextType         = "text"
	atomRelSelf          = "self"
)

type atomRoute struct {
	kind   string
	entity string
	topic  string
	sub    string
	rule   string
}

func parseAtomRoute(p string) atomRoute {
	trimmed := strings.Trim(p, "/")
	if trimmed == "" {
		return atomRoute{kind: atomKindRoot}
	}

	if strings.EqualFold(trimmed, atomNamespaceInfoPath) {
		return atomRoute{kind: atomKindNamespace}
	}

	if strings.EqualFold(trimmed, atomResourcesQueues) {
		return atomRoute{kind: segQueues}
	}

	if strings.EqualFold(trimmed, atomResourcesTopics) {
		return atomRoute{kind: segTopics}
	}

	segs := strings.Split(trimmed, "/")
	si := indexFold(segs, segSubs)

	if si < 1 {
		return atomRoute{kind: atomKindEntity, entity: trimmed}
	}

	topic := strings.Join(segs[:si], "/")
	rest := segs[si+1:]

	if len(rest) == 0 {
		return atomRoute{kind: segSubs, topic: topic}
	}

	ri := indexFold(rest, segRules)
	if ri < 1 {
		return atomRoute{kind: atomKindSubscription, topic: topic, sub: strings.Join(rest, "/")}
	}

	sub := strings.Join(rest[:ri], "/")
	ruleRest := rest[ri+1:]

	if len(ruleRest) == 0 {
		return atomRoute{kind: segRules, topic: topic, sub: sub}
	}

	return atomRoute{kind: atomKindRule, topic: topic, sub: sub, rule: strings.Join(ruleRest, "/")}
}

func indexFold(segs []string, target string) int {
	for i, s := range segs {
		if strings.EqualFold(s, target) {
			return i
		}
	}

	return -1
}

func (h *Handler) resolveAtomNamespace(r *http.Request) (mqdriver.AzureNamespaceRef, error) {
	req, _ := scope.FromContext(r.Context())

	return h.sb.ResolveNamespace(req.DataPlane.Key)
}

func (h *Handler) serveAtomAdmin(w http.ResponseWriter, r *http.Request) {
	nsRef, err := h.resolveAtomNamespace(r)
	if err != nil {
		writeAtomErr(w, err)
		return
	}

	rt := parseAtomRoute(r.URL.Path)

	switch rt.kind {
	case atomKindRoot:
		h.serveAtomDiscovery(w, r, nsRef)
	case atomKindNamespace:
		h.serveAtomNamespace(w, r, nsRef)
	case segQueues:
		serveAtomFeedList(w, r, "Queues", "/$Resources/Queues",
			func() ([]mqdriver.AzureQueue, error) { return h.sb.ListNamespaceQueues(r.Context(), nsRef) },
			queueAtomEntry)
	case segTopics:
		serveAtomFeedList(w, r, "Topics", "/$Resources/Topics",
			func() ([]mqdriver.AzureTopic, error) { return h.sb.ListTopics(r.Context(), nsRef) },
			topicAtomEntry)
	case atomKindEntity:
		h.serveAtomEntity(w, r, nsRef, rt.entity)
	default:
		h.serveAtomSubResource(w, r, nsRef, &rt)
	}
}

func (h *Handler) serveAtomSubResource(w http.ResponseWriter, r *http.Request, nsRef mqdriver.AzureNamespaceRef, rt *atomRoute) {
	switch rt.kind {
	case segSubs:
		serveAtomFeedList(w, r, "Subscriptions", "/"+rt.topic+"/Subscriptions",
			func() ([]mqdriver.AzureSubscription, error) {
				return h.sb.ListSubscriptions(r.Context(), nsRef, rt.topic)
			},
			func(baseURL string, s *mqdriver.AzureSubscription) atomEntry {
				return subscriptionAtomEntry(baseURL, rt.topic, s)
			})
	case atomKindSubscription:
		h.serveAtomSubscription(w, r, nsRef, rt.topic, rt.sub)
	case segRules:
		serveAtomFeedList(w, r, "Rules", "/"+rt.topic+"/Subscriptions/"+rt.sub+"/Rules",
			func() ([]mqdriver.AzureRule, error) {
				return h.sb.ListRules(r.Context(), &mqdriver.AzureSubscriptionRef{Namespace: nsRef, Topic: rt.topic, Name: rt.sub})
			},
			func(baseURL string, rule *mqdriver.AzureRule) atomEntry {
				return ruleAtomEntry(baseURL, rt.topic, rt.sub, rule)
			})
	case atomKindRule:
		h.serveAtomRule(w, r, nsRef, rt.topic, rt.sub, rt.rule)
	default:
		writeDataPlaneError(w, http.StatusNotFound, "The requested path was not found.")
	}
}

func (h *Handler) serveAtomDiscovery(w http.ResponseWriter, r *http.Request, nsRef mqdriver.AzureNamespaceRef) {
	if r.Method != http.MethodGet {
		writeDataPlaneError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	ent, err := h.sb.GetNamespaceEntity(r.Context(), nsRef, "")
	if err != nil {
		writeAtomErr(w, err)
		return
	}

	writeAtomDiscoveryFeed(w, r, nsRef.Name, "/", ent)
}

func writeAtomDiscoveryFeed(w http.ResponseWriter, r *http.Request, title, path string, ent *mqdriver.AzureAtomEntity) {
	baseURL := requestBaseURL(r)
	entries := make([]atomEntry, 0, len(ent.ChildQueues)+len(ent.ChildTopics)+len(ent.ChildPrefixes))

	for i := range ent.ChildQueues {
		entries = append(entries, queueAtomEntry(baseURL, &ent.ChildQueues[i]))
	}

	for i := range ent.ChildTopics {
		entries = append(entries, topicAtomEntry(baseURL, &ent.ChildTopics[i]))
	}

	for _, p := range ent.ChildPrefixes {
		id := baseURL + "/" + p
		entries = append(entries, atomEntry{
			ID:      id,
			Title:   atomText{Type: atomTextType, Text: p},
			Link:    &atomLink{Rel: atomRelSelf, Href: id},
			Content: atomContent{Type: atomContentTypeXML},
		})
	}

	writeAtomFeed(w, baseURL, title, path, sliceAtomPage(r, entries))
}

func (h *Handler) serveAtomNamespace(w http.ResponseWriter, r *http.Request, nsRef mqdriver.AzureNamespaceRef) {
	if r.Method != http.MethodGet {
		writeDataPlaneError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	ns, err := h.sb.GetNamespace(r.Context(), nsRef)
	if err != nil {
		writeAtomErr(w, err)
		return
	}

	baseURL := requestBaseURL(r)
	entry := atomEntry{
		ID:      baseURL + "/",
		Title:   atomText{Type: atomTextType, Text: ns.Name},
		Updated: formatAtomTime(ns.UpdatedAt),
		Content: atomContent{
			Type: atomContentTypeXML,
			Body: atomNamespaceInfo{
				Name:          ns.Name,
				NamespaceType: "Messaging",
				CreatedTime:   formatAtomTime(ns.CreatedAt),
				ModifiedTime:  formatAtomTime(ns.UpdatedAt),
				MessagingSKU:  ns.SKU.Name,
			},
		},
	}

	writeAtomXML(w, http.StatusOK, atomEntryContentType, entry)
}

func serveAtomFeedList[T any](
	w http.ResponseWriter, r *http.Request, title, path string,
	fetch func() ([]T, error), encode func(baseURL string, item *T) atomEntry,
) {
	if r.Method != http.MethodGet {
		writeDataPlaneError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	items, err := fetch()
	if err != nil {
		writeAtomErr(w, err)
		return
	}

	page := sliceAtomPage(r, items)
	baseURL := requestBaseURL(r)
	entries := make([]atomEntry, len(page))

	for i := range page {
		entries[i] = encode(baseURL, &page[i])
	}

	writeAtomFeed(w, baseURL, title, path, entries)
}

func writePutAtomEntity[T any](
	w http.ResponseWriter, isUpdate bool, status int, baseURL string,
	create func() (*T, error), update func() (*T, error), encode func(baseURL string, item *T) atomEntry,
) {
	var (
		item *T
		err  error
	)

	if isUpdate {
		item, err = update()
	} else {
		item, err = create()
	}

	if err != nil {
		writeAtomErr(w, err)
		return
	}

	writeAtomXML(w, status, atomEntryContentType, encode(baseURL, item))
}

func (h *Handler) serveAtomEntity(w http.ResponseWriter, r *http.Request, nsRef mqdriver.AzureNamespaceRef, name string) {
	switch r.Method {
	case http.MethodPut:
		h.putAtomEntity(w, r, nsRef, name)
	case http.MethodGet:
		ent, err := h.sb.GetNamespaceEntity(r.Context(), nsRef, name)
		if err != nil {
			writeAtomErr(w, err)
			return
		}

		baseURL := requestBaseURL(r)
		if ent.Queue != nil {
			writeAtomXML(w, http.StatusOK, atomEntryContentType, queueAtomEntry(baseURL, ent.Queue))
			return
		}

		if ent.Topic != nil {
			writeAtomXML(w, http.StatusOK, atomEntryContentType, topicAtomEntry(baseURL, ent.Topic))
			return
		}

		writeAtomDiscoveryFeed(w, r, name, "/"+name, ent)
	case http.MethodDelete:
		if err := h.sb.DeleteNamespaceEntity(r.Context(), nsRef, name); err != nil {
			writeAtomErr(w, err)
			return
		}

		w.WriteHeader(http.StatusOK)
	default:
		writeDataPlaneError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) putAtomEntity(w http.ResponseWriter, r *http.Request, nsRef mqdriver.AzureNamespaceRef, name string) {
	decoded, err := readAtomEntity(r)
	if err != nil {
		writeDataPlaneError(w, http.StatusBadRequest, "invalid Atom XML body: "+err.Error())
		return
	}

	isUpdate := r.Header.Get("If-Match") != ""
	status := http.StatusCreated

	if isUpdate {
		status = http.StatusOK
	}

	baseURL := requestBaseURL(r)

	if decoded.kind == atomKindQueue {
		writePutAtomEntity(w, isUpdate, status, baseURL,
			func() (*mqdriver.AzureQueue, error) {
				return h.sb.CreateNamespaceQueue(r.Context(), nsRef, name, decoded.queue)
			},
			func() (*mqdriver.AzureQueue, error) {
				return h.sb.UpdateNamespaceQueue(r.Context(), nsRef, name, decoded.queue)
			},
			queueAtomEntry)

		return
	}

	writePutAtomEntity(w, isUpdate, status, baseURL,
		func() (*mqdriver.AzureTopic, error) { return h.sb.CreateTopic(r.Context(), nsRef, name, decoded.topic) },
		func() (*mqdriver.AzureTopic, error) { return h.sb.UpdateTopic(r.Context(), nsRef, name, decoded.topic) },
		topicAtomEntry)
}

func (h *Handler) serveAtomSubscription(
	w http.ResponseWriter, r *http.Request, nsRef mqdriver.AzureNamespaceRef, topic, name string,
) {
	switch r.Method {
	case http.MethodPut:
		in, err := readAtomSubscription(r)
		if err != nil {
			writeAtomDecodeErr(w, err)
			return
		}

		isUpdate := r.Header.Get("If-Match") != ""
		status := http.StatusCreated

		if isUpdate {
			status = http.StatusOK
		}

		writePutAtomEntity(w, isUpdate, status, requestBaseURL(r),
			func() (*mqdriver.AzureSubscription, error) {
				return h.sb.CreateSubscription(r.Context(), nsRef, topic, name, in)
			},
			func() (*mqdriver.AzureSubscription, error) {
				return h.sb.UpdateSubscription(r.Context(), nsRef, topic, name, in)
			},
			func(baseURL string, s *mqdriver.AzureSubscription) atomEntry {
				return subscriptionAtomEntry(baseURL, topic, s)
			})
	case http.MethodGet:
		sub, err := h.sb.GetSubscription(r.Context(), nsRef, topic, name)
		if err != nil {
			writeAtomErr(w, err)
			return
		}

		writeAtomXML(w, http.StatusOK, atomEntryContentType, subscriptionAtomEntry(requestBaseURL(r), topic, sub))
	case http.MethodDelete:
		if err := h.sb.DeleteNamespaceSubscription(r.Context(), nsRef, topic, name); err != nil {
			writeAtomErr(w, err)
			return
		}

		w.WriteHeader(http.StatusOK)
	default:
		writeDataPlaneError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (h *Handler) serveAtomRule(
	w http.ResponseWriter, r *http.Request, nsRef mqdriver.AzureNamespaceRef, topic, sub, name string,
) {
	ref := &mqdriver.AzureSubscriptionRef{Namespace: nsRef, Topic: topic, Name: sub}

	switch r.Method {
	case http.MethodPut:
		in, err := readAtomRule(r)
		if err != nil {
			writeAtomDecodeErr(w, err)
			return
		}

		isUpdate := r.Header.Get("If-Match") != ""
		status := http.StatusCreated

		if isUpdate {
			status = http.StatusOK
		}

		writePutAtomEntity(w, isUpdate, status, requestBaseURL(r),
			func() (*mqdriver.AzureRule, error) { return h.sb.CreateRule(r.Context(), ref, name, in) },
			func() (*mqdriver.AzureRule, error) { return h.sb.UpdateRule(r.Context(), ref, name, in) },
			func(baseURL string, rule *mqdriver.AzureRule) atomEntry {
				return ruleAtomEntry(baseURL, topic, sub, rule)
			})
	case http.MethodGet:
		rule, err := h.sb.GetRule(r.Context(), ref, name)
		if err != nil {
			writeAtomErr(w, err)
			return
		}

		writeAtomXML(w, http.StatusOK, atomEntryContentType, ruleAtomEntry(requestBaseURL(r), topic, sub, rule))
	case http.MethodDelete:
		if err := h.sb.DeleteNamespaceRule(r.Context(), ref, name); err != nil {
			writeAtomErr(w, err)
			return
		}

		w.WriteHeader(http.StatusOK)
	default:
		writeDataPlaneError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func writeAtomFeed(w http.ResponseWriter, baseURL, title, path string, entries []atomEntry) {
	feed := atomFeed{
		Title:   atomText{Type: atomTextType, Text: title},
		ID:      baseURL + path,
		Link:    atomLink{Rel: atomRelSelf, Href: baseURL + path},
		Entries: entries,
	}

	writeAtomXML(w, http.StatusOK, atomFeedContentType, feed)
}

func sliceAtomPage[T any](r *http.Request, items []T) []T {
	skip := 0

	if raw := r.URL.Query().Get("$skip"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			skip = n
		}
	}

	if skip >= len(items) {
		return nil
	}

	items = items[skip:]

	if raw := r.URL.Query().Get("$top"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n < len(items) {
			items = items[:n]
		}
	}

	return items
}

func writeAtomDecodeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, errUnsupportedAtomFeature) {
		writeDataPlaneError(w, http.StatusNotImplemented, err.Error())
		return
	}

	writeDataPlaneError(w, http.StatusBadRequest, "invalid Atom XML body: "+err.Error())
}

func writeAtomErr(w http.ResponseWriter, err error) {
	e := azurearm.Errors().Resolve(err)
	writeDataPlaneError(w, e.Status, cerrors.Message(err))
}
