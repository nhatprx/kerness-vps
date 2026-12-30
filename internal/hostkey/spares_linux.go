package hostkey

import (
	"os"
	"slices"
	"strings"
)

var mounts = "/proc/self/mountinfo" // a test can change it

// Spares are the folders in which a spare key can be: the drives of this computer, and the current folder. Network drives are
// not among them, because they may never answer.
func Spares() (places []string) {
	raw, _ := os.ReadFile(mounts)
	for line := range strings.Lines(string(raw)) {
		// such as: 36 35 98:0 / /media/me/STICK rw,noatime shared:1 - ext3 /dev/sdb1 rw
		where, what, _ := strings.Cut(line, " - ")
		left, right := strings.Fields(where), strings.Fields(what)
		if len(left) < 5 || len(right) < 2 || !strings.HasPrefix(right[1], "/dev/") || strings.HasPrefix(right[1], "/dev/loop") {
			continue
		}
		if place := unescape.Replace(left[4]); !slices.Contains(places, place) {
			places = append(places, place)
		}
	}
	if here, err := os.Getwd(); err == nil && !slices.Contains(places, here) {
		places = append(places, here)
	}
	return places
}

// unescape is for what Linux writes instead of a space, a tab, a line break and a backslash.
var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
