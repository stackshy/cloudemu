package databricks

import "net/http"

// Reply writes view(v), or the error of the driver call that returned them.
func Reply[V, T any](w http.ResponseWriter, v V, err error, view func(V) T) {
	if err != nil {
		dpWriteErr(w, err)

		return
	}

	dpJSON(w, view(v))
}

// ReplyEmpty answers a driver call that returns nothing but err.
func ReplyEmpty(w http.ResponseWriter, err error) {
	Reply(w, struct{}{}, err, func(v struct{}) struct{} { return v })
}

// Views renders a list with the view of one item.
func Views[V, T any](in []V, view func(*V) T) []T {
	out := make([]T, 0, len(in))
	for i := range in {
		out = append(out, view(&in[i]))
	}

	return out
}

// Forced reports whether a delete asks for the object's content to go too.
func Forced(r *http.Request) bool { return queryIsTrue(r, "force") }

func queryIsTrue(r *http.Request, name string) bool { return r.URL.Query().Get(name) == "true" }
