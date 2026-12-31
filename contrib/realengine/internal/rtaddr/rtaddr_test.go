package rtaddr

import "testing"

func TestListen(t *testing.T) {
	for _, tc := range []struct {
		host, endpoint string
		loopback, all  bool
	}{
		{"", "127.0.0.1", true, false},
		{"localhost", "127.0.0.1", true, false},
		{"127.0.0.1", "127.0.0.1", true, false},
		{"::1", "127.0.0.1", true, false},
		{"0.0.0.0", "127.0.0.1", false, true},
		{"::", "127.0.0.1", false, true},
		{"192.0.2.7", "192.0.2.7", false, false},
	} {
		l := New(tc.host)
		if l.Endpoint() != tc.endpoint || l.Loopback() != tc.loopback || l.All() != tc.all {
			t.Errorf("New(%q): endpoint %s, loopback %v, all %v", tc.host, l.Endpoint(), l.Loopback(), l.All())
		}
	}
}
