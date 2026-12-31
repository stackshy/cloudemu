package persist

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// mountPointField is where a line of mountinfo names the mount point.
const mountPointField = 4

// isMount reports whether something is mounted on file itself. A bind mount can
// be from the file system of its directory, so the device does not tell. Without
// /proc nothing is known to be one.
func isMount(file string) bool {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return false
	}

	defer f.Close()

	abs, err := filepath.Abs(file)
	if err != nil {
		return false
	}

	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return false
	}

	return mountedAt(f, abs)
}

// mountedAt reports whether mountinfo has a mount at file.
func mountedAt(mountinfo io.Reader, file string) bool {
	for lines := bufio.NewScanner(mountinfo); lines.Scan(); {
		fields := strings.Fields(lines.Text())
		if len(fields) > mountPointField && unescape(fields[mountPointField]) == file {
			return true
		}
	}

	return false
}

// unescape undoes the octal escapes that mountinfo has for white space and
// backslashes, such as \040 for a space.
func unescape(s string) string {
	const digits, base, bits = 3, 8, 8

	var b strings.Builder

	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+digits < len(s) {
			if c, err := strconv.ParseUint(s[i+1:i+1+digits], base, bits); err == nil {
				b.WriteByte(byte(c))

				i += digits

				continue
			}
		}

		b.WriteByte(s[i])
	}

	return b.String()
}
