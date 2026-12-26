// archguard:path providers/aws/s3/copy_test.go

package s3

import "testing"

type reader struct{}

func (reader) Peek() {}

func TestCopy(t *testing.T) {
	t.Skip("flaky") // want
}

func TestList(t *testing.T) {
	t.Run("sub", func(t *testing.T) {
		if testing.Short() {
			t.SkipNow() // want
		}
	})
}

func requireDisk(tb testing.TB) {
	tb.Helper()
	tb.Skipf("no disk: %d", 1) // want
}

func TestRuns(t *testing.T) {
	const text = `t.Skip("in a string")`

	reader{}.Peek()
	t.Log(text)
}
