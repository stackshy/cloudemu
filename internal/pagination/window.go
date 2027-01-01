package pagination

// End is where a page of size items that starts at start ends, in a list of
// total items. It compares without adding start and size, so a huge page size
// cannot overflow. start must be in [0,total] and size must not be negative.
func End(start, size, total int) int {
	if size < total-start {
		return start + size
	}

	return total
}
