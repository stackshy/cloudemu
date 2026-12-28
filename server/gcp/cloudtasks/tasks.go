package cloudtasks

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	cerrors "github.com/stackshy/cloudemu/v2/errors"
	"github.com/stackshy/cloudemu/v2/internal/pagination"
	"github.com/stackshy/cloudemu/v2/server/wire/gcprest"
	ctdriver "github.com/stackshy/cloudemu/v2/services/cloudtasks/driver"
)

const verbRun = "run"

// taskJSON is the wire shape of a Cloud Tasks Task. The request blocks are
// opaque JSON so they round-trip verbatim.
type taskJSON struct {
	Name                 string          `json:"name,omitempty"`
	ScheduleTime         string          `json:"scheduleTime,omitempty"`
	CreateTime           string          `json:"createTime,omitempty"`
	DispatchDeadline     string          `json:"dispatchDeadline,omitempty"`
	DispatchCount        int64           `json:"dispatchCount,omitempty"`
	ResponseCount        int64           `json:"responseCount,omitempty"`
	FirstAttempt         *attemptJSON    `json:"firstAttempt,omitempty"`
	LastAttempt          *attemptJSON    `json:"lastAttempt,omitempty"`
	HTTPRequest          json.RawMessage `json:"httpRequest,omitempty"`
	AppEngineHTTPRequest json.RawMessage `json:"appEngineHttpRequest,omitempty"`
	View                 string          `json:"view,omitempty"`
}

type attemptJSON struct {
	DispatchTime string `json:"dispatchTime,omitempty"`
}

type createTaskRequest struct {
	Task         taskJSON `json:"task"`
	ResponseView string   `json:"responseView,omitempty"`
}

type runTaskRequest struct {
	ResponseView string `json:"responseView,omitempty"`
}

type listTasksResponse struct {
	Tasks         []taskJSON `json:"tasks,omitempty"`
	NextPageToken string     `json:"nextPageToken,omitempty"`
}

func attemptOf(t time.Time) *attemptJSON {
	if t.IsZero() {
		return nil
	}

	return &attemptJSON{DispatchTime: formatTime(t)}
}

// toTaskJSON renders a task. The BASIC view (the default) omits the App Engine
// request body.
func toTaskJSON(t *ctdriver.Task, view string) taskJSON {
	if view != ctdriver.ViewFull {
		view = ctdriver.ViewBasic
	}

	return taskJSON{
		Name:                 t.Name,
		ScheduleTime:         formatTime(t.ScheduleTime),
		CreateTime:           formatTime(t.CreateTime),
		DispatchDeadline:     t.DispatchDeadline,
		DispatchCount:        t.DispatchCount,
		ResponseCount:        t.ResponseCount,
		FirstAttempt:         attemptOf(t.FirstAttemptTime),
		LastAttempt:          attemptOf(t.LastAttemptTime),
		HTTPRequest:          t.HTTPRequest,
		AppEngineHTTPRequest: basicAppEngine(t.AppEngineHTTPRequest, view),
		View:                 view,
	}
}

func basicAppEngine(raw json.RawMessage, view string) json.RawMessage {
	if view == ctdriver.ViewFull || len(raw) == 0 {
		return raw
	}

	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return raw
	}

	delete(m, "body")

	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}

	return out
}

// normalizeView maps the responseView/view query value (name or ordinal).
func normalizeView(v string) string {
	switch v {
	case ctdriver.ViewFull, "2":
		return ctdriver.ViewFull
	default:
		return ctdriver.ViewBasic
	}
}

func (h *Handler) serveTasks(w http.ResponseWriter, r *http.Request, rt route) {
	if rt.task.id == "" {
		switch r.Method {
		case http.MethodPost:
			h.createTask(w, r, rt)
		case http.MethodGet:
			h.listTasks(w, r, rt)
		default:
			writeUnsupported(w)
		}

		return
	}

	switch {
	case rt.task.verb == "" && r.Method == http.MethodGet:
		h.getTask(w, r, rt)
	case rt.task.verb == "" && r.Method == http.MethodDelete:
		h.deleteTask(w, rt, r)
	case rt.task.verb == verbRun && r.Method == http.MethodPost:
		h.runTask(w, r, rt)
	default:
		writeUnsupported(w)
	}
}

func (h *Handler) createTask(w http.ResponseWriter, r *http.Request, rt route) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, gcprest.MaxBodyBytes))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "read body: "+err.Error()))
		return
	}

	var req createTaskRequest
	if len(body) > 0 {
		if uerr := json.Unmarshal(normalizeEnumNumbers(body), &req); uerr != nil {
			gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+uerr.Error()))
			return
		}
	}

	cfg := &ctdriver.TaskConfig{
		Name:                 req.Task.Name,
		DispatchDeadline:     req.Task.DispatchDeadline,
		HTTPRequest:          req.Task.HTTPRequest,
		AppEngineHTTPRequest: req.Task.AppEngineHTTPRequest,
	}

	if req.Task.ScheduleTime != "" {
		ts, perr := time.Parse(time.RFC3339Nano, req.Task.ScheduleTime)
		if perr != nil {
			gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid scheduleTime: "+perr.Error()))
			return
		}

		cfg.ScheduleTime = ts
	}

	t, err := h.queues.CreateTask(r.Context(), rt.fullName(), cfg)
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toTaskJSON(t, normalizeView(req.ResponseView)))
}

func (h *Handler) getTask(w http.ResponseWriter, r *http.Request, rt route) {
	t, err := h.queues.GetTask(r.Context(), rt.fullTaskName())
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toTaskJSON(t, normalizeView(r.URL.Query().Get("responseView"))))
}

func (h *Handler) listTasks(w http.ResponseWriter, r *http.Request, rt route) {
	tasks, err := h.queues.ListTasks(r.Context(), rt.fullName())
	if err != nil {
		writeCErr(w, err)
		return
	}

	page, err := pagination.KeyedPage(tasks,
		func(v ctdriver.Task) []string { return []string{v.Name} }, pagination.Ascending,
		pageToken(r), pageSize(r))
	if err != nil {
		gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid pageToken"))
		return
	}

	view := normalizeView(r.URL.Query().Get("responseView"))
	out := make([]taskJSON, 0, len(page.Items))

	for i := range page.Items {
		out = append(out, toTaskJSON(&page.Items[i], view))
	}

	gcprest.WriteJSON(w, http.StatusOK, listTasksResponse{Tasks: out, NextPageToken: page.NextPageToken})
}

func (h *Handler) deleteTask(w http.ResponseWriter, rt route, r *http.Request) {
	if err := h.queues.DeleteTask(r.Context(), rt.fullTaskName()); err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, struct{}{})
}

func (h *Handler) runTask(w http.ResponseWriter, r *http.Request, rt route) {
	var req runTaskRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, gcprest.MaxBodyBytes)).Decode(&req); err != nil && err != io.EOF {
			gcprest.WriteCErr(w, cerrors.New(cerrors.InvalidArgument, "invalid JSON: "+err.Error()))
			return
		}
	}

	t, err := h.queues.RunTask(r.Context(), rt.fullTaskName())
	if err != nil {
		writeCErr(w, err)
		return
	}

	gcprest.WriteJSON(w, http.StatusOK, toTaskJSON(t, normalizeView(req.ResponseView)))
}
