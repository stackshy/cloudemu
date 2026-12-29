package scope

import "testing"

func TestFromPath(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"/compute/v1/projects/p1/zones/z/instances/x", "p1"},
		{"projects/p2/topics/t", "p2"},
		{"https://pubsub.googleapis.com/v1/projects/p3/topics/t", "p3"},
		{"//storage.googleapis.com/projects/p4/buckets/b", "p4"},
		{"/storage/v1/b/bucket", ""},
		{"projects/", ""},
	}

	for _, tc := range tests {
		if got := FromPath(tc.in); got != tc.want {
			t.Errorf("FromPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestKeySplit(t *testing.T) {
	p, l, ok := Split(Key("p-a", "sec1"))
	if !ok || p != "p-a" || l != "sec1" {
		t.Fatalf("Split(Key) = %q %q %v", p, l, ok)
	}

	if _, l, ok := Split("bare"); ok || l != "bare" {
		t.Fatalf("Split(bare) = %q %v", l, ok)
	}
}
