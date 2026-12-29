package cloudlogging

import (
	"net/http"
	"strings"

	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	logdriver "github.com/stackshy/cloudemu/v2/services/logging/driver"
)

// logSinkJSON is the Cloud Logging LogSink resource.
type logSinkJSON struct {
	Name              string           `json:"name,omitempty"`
	Destination       string           `json:"destination,omitempty"`
	Filter            string           `json:"filter,omitempty"`
	Description       string           `json:"description,omitempty"`
	Disabled          bool             `json:"disabled,omitempty"`
	IncludeChildren   bool             `json:"includeChildren,omitempty"`
	InterceptChildren bool             `json:"interceptChildren,omitempty"`
	Exclusions        []exclusionJSON  `json:"exclusions,omitempty"`
	BigqueryOptions   *bigqueryOptions `json:"bigqueryOptions,omitempty"`
	WriterIdentity    string           `json:"writerIdentity,omitempty"`
	CreateTime        string           `json:"createTime,omitempty"`
	UpdateTime        string           `json:"updateTime,omitempty"`
}

type bigqueryOptions struct {
	UsePartitionedTables bool `json:"usePartitionedTables,omitempty"`
}

func (b *logSinkJSON) exclusions() []logdriver.LogExclusion {
	out := make([]logdriver.LogExclusion, 0, len(b.Exclusions))
	for i := range b.Exclusions {
		out = append(out, *b.Exclusions[i].toDriver())
	}

	return out
}

func (b *logSinkJSON) partitioned() bool {
	return b.BigqueryOptions != nil && b.BigqueryOptions.UsePartitionedTables
}

func toSinkJSON(s *logdriver.LogSink) logSinkJSON {
	out := logSinkJSON{
		Name: s.Name, Destination: s.Destination, Filter: s.Filter, Description: s.Description,
		Disabled: s.Disabled, IncludeChildren: s.IncludeChildren, InterceptChildren: s.InterceptChildren,
		WriterIdentity: s.WriterIdentity, CreateTime: formatTime(s.CreatedAt), UpdateTime: formatTime(s.UpdatedAt),
	}

	if s.UsePartitionedTables {
		out.BigqueryOptions = &bigqueryOptions{UsePartitionedTables: true}
	}

	for i := range s.Exclusions {
		out.Exclusions = append(out.Exclusions, toExclusionJSON(&s.Exclusions[i]))
	}

	return out
}

// requestedWriter reads the writer identity asked for in the query;
// writerIdentity itself is output only.
func requestedWriter(r *http.Request) string {
	if custom := r.URL.Query().Get("customWriterIdentity"); custom != "" {
		return custom
	}

	if strings.EqualFold(r.URL.Query().Get("uniqueWriterIdentity"), "true") {
		return logdriver.UniqueWriterIdentity
	}

	return ""
}

func serveSinks(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	update := func() { updateSink(w, r, gcp, rt) }

	crud{
		list: func() {
			sinks, err := gcp.ListSinks(r.Context(), rt.parent)
			respondList(w, r, "sinks", sinks, err, toSinkJSON)
		},
		create: func() { createSink(w, r, gcp, rt.parent) },
		get: func() {
			s, err := gcp.GetSink(r.Context(), rt.parent, rt.id)
			respond(w, s, err, toSinkJSON)
		},
		patch:  update,
		put:    update,
		remove: func() { respondEmpty(w, gcp.DeleteSink(r.Context(), rt.parent, rt.id)) },
	}.serve(w, r, rt.id)
}

func createSink(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, parent string) {
	var body logSinkJSON
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	s, err := gcp.CreateSink(r.Context(), parent, &logdriver.LogSink{
		Name: body.Name, Destination: body.Destination, Filter: body.Filter, Description: body.Description,
		Disabled: body.Disabled, IncludeChildren: body.IncludeChildren, InterceptChildren: body.InterceptChildren,
		Exclusions: body.exclusions(), UsePartitionedTables: body.partitioned(), WriterIdentity: requestedWriter(r),
	})
	respond(w, s, err, toSinkJSON)
}

// defaultSinkUpdateMask is the documented field set of a sink update without
// an updateMask.
const defaultSinkUpdateMask = "destination,filter,includeChildren"

func updateSink(w http.ResponseWriter, r *http.Request, gcp logdriver.GCPLogging, rt *route) {
	var body logSinkJSON
	if !gcprest.DecodeJSON(w, r, &body) {
		return
	}

	mask := r.URL.Query().Get("updateMask")
	if mask == "" {
		mask = defaultSinkUpdateMask
	}

	s, err := gcp.UpdateSink(r.Context(), rt.parent, rt.id, &logdriver.SinkUpdate{
		Destination: body.Destination, SetDestination: maskHas(mask, "destination"),
		Filter: body.Filter, SetFilter: maskHas(mask, "filter"),
		Description: body.Description, SetDescription: maskHas(mask, "description"),
		Disabled: body.Disabled, SetDisabled: maskHas(mask, "disabled"),
		IncludeChildren: body.IncludeChildren, SetIncludeChildren: maskHas(mask, "includeChildren"),
		InterceptChildren: body.InterceptChildren, SetIntercept: maskHas(mask, "interceptChildren"),
		Exclusions: body.exclusions(), SetExclusions: maskHas(mask, "exclusions"),
		UsePartitioned: body.partitioned(), SetUsePartitioned: maskHas(mask, "bigqueryOptions"),
		WriterIdentity: requestedWriter(r),
	})
	respond(w, s, err, toSinkJSON)
}
