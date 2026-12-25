package lifecycle

import (
	"errors"
	"io"
	"testing"
)

type countingCloser struct {
	n   int
	err error
}

func (c *countingCloser) Close() error {
	c.n++

	return c.err
}

type noCloser struct{}

func TestDiscoverFindsExportedClosersOnce(t *testing.T) {
	shared := &countingCloser{}
	failing := &countingCloser{err: errors.New("boom")}

	p := &struct {
		A       *countingCloser
		B       *countingCloser // the same value as A, as AWS regions share globals
		C       io.Closer       // an interface field holding a closer
		Nil     *countingCloser
		NilIfc  io.Closer
		Plain   *noCloser
		private *countingCloser
	}{A: shared, B: shared, C: failing, Plain: &noCloser{}, private: &countingCloser{}}

	got := Discover(p)
	if len(got) != 2 {
		t.Fatalf("Discover found %d closers, want 2 (A once, C)", len(got))
	}

	if err := CloseAll(got...); err == nil || err.Error() != "boom" {
		t.Fatalf("CloseAll = %v, want the failing closer's error", err)
	}

	if shared.n != 1 || failing.n != 1 || p.private.n != 0 {
		t.Fatalf("closed shared %d, failing %d, private %d times; want 1, 1, 0", shared.n, failing.n, p.private.n)
	}

	if Discover(nil) != nil || Discover(3) != nil {
		t.Fatal("Discover of a non-struct found closers")
	}
}
