package resourcemanager

import (
	"strconv"

	"github.com/stackshy/cloudemu/v2/internal/pagination"
)

const defaultPage = 50

// paginate slices all by an optional pageSize and an offset pageToken.
func paginate[T any](all []T, size, token string) (page []T, next string) {
	n, err := strconv.Atoi(size)
	if err != nil || n <= 0 {
		n = defaultPage
	}

	start, _ := strconv.Atoi(token)
	if start < 0 || start > len(all) {
		start = 0
	}

	end := pagination.End(start, n, len(all))
	if end >= len(all) {
		return all[start:], ""
	}

	return all[start:end], strconv.Itoa(end)
}
