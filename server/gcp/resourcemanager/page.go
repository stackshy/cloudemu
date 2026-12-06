package resourcemanager

import "strconv"

const defaultPage = 50

// paginate slices all by an optional pageSize and an offset pageToken.
func paginate(all []*project, size, token string) (page []*project, next string) {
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
