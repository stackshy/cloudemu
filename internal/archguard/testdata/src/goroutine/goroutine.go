package goroutine

import (
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
)

type worker struct{ wg sync.WaitGroup }

func (w *worker) start(f func()) {
	go f() // want

	go func() { // want
		f()
	}()

	time.AfterFunc(time.Second, f) // want
	w.wg.Go(f)                     // want

	var g errgroup.Group
	g.Go(func() error { return nil }) // want
}

func (w *worker) inline(f func()) {
	f()
	timer := time.NewTimer(time.Second)
	_ = timer
}
