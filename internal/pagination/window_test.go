package pagination

import (
	"math"
	"slices"
	"testing"
)

func TestHugePageSizeWithAToken(t *testing.T) {
	items := []string{"a", "b", "c"}

	for _, size := range []int{math.MaxInt, math.MaxInt - 1} {
		page, err := Paginate(items, EncodeToken(1), size)
		if err != nil || !slices.Equal(page.Items, items[1:]) || page.HasMore {
			t.Errorf("Paginate(size %d) = %+v, %v; want b and c, no more", size, page, err)
		}

		key := func(s string) []string { return []string{s} }

		first, err := KeyedPage(items, key, Ascending, "", 1)
		if err != nil {
			t.Fatal(err)
		}

		rest, err := KeyedPage(items, key, Ascending, first.NextPageToken, size)
		if err != nil || !slices.Equal(rest.Items, items[1:]) || rest.NextPageToken != "" {
			t.Errorf("KeyedPage(size %d) = %+v, %v; want b and c, no token", size, rest, err)
		}
	}

	for _, tc := range []struct{ start, size, total, want int }{
		{0, 2, 3, 2}, {1, 2, 3, 3}, {3, 1, 3, 3}, {1, math.MaxInt, 3, 3},
	} {
		if got := End(tc.start, tc.size, tc.total); got != tc.want {
			t.Errorf("End(%d, %d, %d) = %d, want %d", tc.start, tc.size, tc.total, got, tc.want)
		}
	}
}
