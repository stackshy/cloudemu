package rowset

import "testing"

func TestCutHalf(t *testing.T) {
	for leg, want := range map[string]struct {
		whole string
		half  int
	}{
		"aws-serve-1": {"aws-serve", 1}, "aws-serve-2": {"aws-serve", 2}, "aws-serve": {"aws-serve", 0}, "gcp": {"gcp", 0},
		"aws-serve-3": {"aws-serve-3", 0}, "k8s": {"k8s", 0},
	} {
		if whole, half := CutHalf(leg); whole != want.whole || half != want.half {
			t.Errorf("CutHalf(%s) = %s, %d, want %s, %d", leg, whole, half, want.whole, want.half)
		}
	}
}

// TestInHalf wants each row in one half, and a new one in the second.
func TestInHalf(t *testing.T) {
	for _, row := range append(firstHalf(), "a-new-fixture") {
		in := 0

		for _, h := range Halves() {
			if InHalf(h, row) {
				in++
			}
		}

		if in != 1 || !InHalf(0, row) {
			t.Errorf("%s is in %d halves, and in the whole leg: %v", row, in, InHalf(0, row))
		}
	}

	if !InHalf(2, "a-new-fixture") {
		t.Error("a new fixture is not in the second half")
	}
}
