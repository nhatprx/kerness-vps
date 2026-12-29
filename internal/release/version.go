package release

import (
	"cmp"
	"regexp"
	"strconv"
)

// Version of this program. The scripts that build a release set it. It is empty in a build for development, which gets no
// updates.
var Version string

// versionForm is a part of what npm takes. A build of deploy/deploy.sh is the next version with "-dev." and the time.
var versionForm = regexp.MustCompile(`^(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})\.(0|[1-9]\d{0,5})(?:-dev\.(20\d{10}))?$`)

// released stands for the time of a version that was released: it comes after all builds before it.
const released = 1 << 62

// parse returns what counts for the order. As texts, 1.10.0 would be older than 1.9.0.
func parse(version string) (numbers [4]int64, ok bool) {
	found := versionForm.FindStringSubmatch(version)
	if found == nil {
		return numbers, false
	}
	for i := range numbers {
		numbers[i], _ = strconv.ParseInt(found[i+1], 10, 64)
	}
	if found[4] == "" {
		numbers[3] = released
	}
	return numbers, true
}

// Valid is only true for a version that can be released. Such a text is also safe in an address and in the name of a file.
func Valid(version string) bool {
	numbers, ok := parse(version)
	return ok && numbers[3] == released
}

// IsNewer is false when one of the two is not a version, as in a build for development.
func IsNewer(version, installed string) bool {
	a, ok := parse(version)
	b, okInstalled := parse(installed)
	if !ok || !okInstalled {
		return false
	}
	for i := range a {
		if order := cmp.Compare(a[i], b[i]); order != 0 {
			return order > 0
		}
	}
	return false
}
