package kubernetes

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"

	k8s "github.com/stackshy/cloudemu/v2/providers/kubernetes"
)

// deleteOptions is the parse of a delete's DeleteOptions.
type deleteOptions struct {
	opts metav1.DeleteOptions
	err  error
}

// queryOptions reads the options a request states in its query and headers.
func queryOptions(r *http.Request) k8s.Options {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))

	return k8s.Options{
		DryRun:        q["dryRun"],
		FieldManager:  q.Get("fieldManager"),
		Force:         q.Get("force") == queryTrue,
		UserAgent:     r.UserAgent(),
		LabelSelector: q.Get("labelSelector"),
		FieldSelector: q.Get("fieldSelector"),
		Limit:         limit,
		Continue:      q.Get("continue"),
		Container:     q.Get("container"),

		ResourceVersion:     q.Get("resourceVersion"),
		SendInitialEvents:   q.Get("sendInitialEvents") == queryTrue,
		AllowWatchBookmarks: q.Get("allowWatchBookmarks") == queryTrue,
		TimeoutSeconds:      watchTimeout(q.Get("timeoutSeconds")),
	}
}

// readDeleteOptions decodes the DeleteOptions of a delete, deletecollection
// or eviction. kubectl and client-go state them in the body, which for an
// eviction is an Eviction carrying them. As in the apiserver, a delete with
// no body takes its options from the query.
func readDeleteOptions(r *http.Request, route *resourceRoute) (metav1.DeleteOptions, error) {
	var opts metav1.DeleteOptions

	eviction := route.Subresource == subresourceEviction

	body, err := io.ReadAll(r.Body)
	if err != nil {
		return opts, badRequest("k8s api: read body: " + err.Error())
	}

	if len(body) == 0 {
		if eviction {
			return opts, nil
		}

		return queryDeleteOptions(r.URL.Query())
	}

	if strings.Contains(r.Header.Get("Content-Type"), "yaml") {
		if body, err = yaml.ToJSON(body); err != nil {
			return opts, badRequest("k8s api: decode body: " + err.Error())
		}
	}

	if !eviction {
		err := decodeOptions(body, &opts)

		return opts, err
	}

	var ev policyv1.Eviction
	if err := decodeOptions(body, &ev); err != nil {
		return opts, err
	}

	if ev.Name != route.Name {
		return opts, badRequest("name in URL does not match name in Eviction object")
	}

	if ev.DeleteOptions != nil {
		opts = *ev.DeleteOptions
	}

	return opts, nil
}

// decodeOptions decodes the body of a delete or an eviction.
func decodeOptions(body []byte, v any) error {
	body, err := jsonBody(body)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(body, v); err != nil {
		return badRequest("k8s api: decode body: " + err.Error())
	}

	return nil
}

// queryDeleteOptions reads the DeleteOptions a client states as query
// parameters.
func queryDeleteOptions(q url.Values) (metav1.DeleteOptions, error) {
	opts := metav1.DeleteOptions{DryRun: q["dryRun"]}

	if v := q.Get("propagationPolicy"); v != "" {
		policy := metav1.DeletionPropagation(v)
		opts.PropagationPolicy = &policy
	}

	if v := q.Get("gracePeriodSeconds"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return opts, badRequest("k8s api: gracePeriodSeconds: " + err.Error())
		}

		opts.GracePeriodSeconds = &n
	}

	if v := q.Get("orphanDependents"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return opts, badRequest("k8s api: orphanDependents: " + err.Error())
		}

		opts.OrphanDependents = &b //nolint:staticcheck // SA1019: the apiserver still honors orphanDependents.
	}

	return opts, nil
}
