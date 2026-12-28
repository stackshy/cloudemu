package resourcemanager

import (
	"strconv"

	"github.com/stackshy/cloudemu/v2/services/resourcemanager/driver"
)

const defaultPage = 50

// paginate slices all by an optional pageSize and an offset pageToken.
func paginate(all []*driver.Project, size, token string) (page []*driver.Project, next string) {
	n, err := strconv.Atoi(size)
	if err != nil || n <= 0 {
		n = defaultPage
	}

	start, _ := strconv.Atoi(token)
	if start < 0 || start > len(all) {
		start = 0
	}

	end := start + n
	if end >= len(all) {
		return all[start:], ""
	}

	return all[start:end], strconv.Itoa(end)
}
