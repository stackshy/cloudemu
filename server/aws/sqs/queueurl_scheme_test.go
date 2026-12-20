package sqs

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"
)

func TestLocalURLUsesTheSchemeTheClientUsed(t *testing.T) {
	const stored = "https://sqs.us-east-1.amazonaws.com/123456789012/orders"

	cases := []struct {
		name      string
		forwarded string
		tls       bool
		want      string
	}{
		{"plain", "", false, "http://emu.local/123456789012/orders"},
		{"tls", "", true, "https://emu.local/123456789012/orders"},
		{"proxy terminated tls", "https", false, "https://emu.local/123456789012/orders"},
		{"first of a proxy chain", "HTTPS, http", false, "https://emu.local/123456789012/orders"},
		{"proxy says http over tls", "http", true, "http://emu.local/123456789012/orders"},
		{"unknown value ignored", "ws", false, "http://emu.local/123456789012/orders"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "http://emu.local/", nil)
			if tc.forwarded != "" {
				r.Header.Set("X-Forwarded-Proto", tc.forwarded)
			}

			if tc.tls {
				r.TLS = &tls.ConnectionState{}
			}

			if got := localURL(r, stored); got != tc.want {
				t.Errorf("localURL = %q, want %q", got, tc.want)
			}
		})
	}
}
