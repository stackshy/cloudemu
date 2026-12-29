package outbound

import (
	"net/http"
	"time"
)

var shared = &http.Client{Timeout: time.Second} // want

func clients() {
	_ = http.Client{}                               // want
	_ = &http.Transport{MaxIdleConns: 1}            // want
	_ = http.DefaultClient                          // want
	_ = http.DefaultTransport                       // want
	_, _ = http.Get("http://127.0.0.1:9")           // want
	_, _ = http.Post("http://127.0.0.1:9", "", nil) // want

	_, _ = http.PostForm("http://127.0.0.1:9", nil) // want
	_, _ = http.Head("http://127.0.0.1:9")          // want
	_ = new(http.Client)                            // want

	var zero http.Client // want

	_ = zero

	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:9", nil)
	_ = req
	_ = shared
}
