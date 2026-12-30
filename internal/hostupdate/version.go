package hostupdate

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"vps-control/internal/release"
)

// answersWithin is enough for a program that a virus scanner looks at first.
const answersWithin = 20 * time.Second

// VersionOf asks one of our installed programs. It is "" when that is not there, is broken or is a build for development. The
// program runs with the rights of this one, so it has to be where only administrators can write.
func VersionOf(ctx context.Context, program string) string {
	ctx, cancel := context.WithTimeout(ctx, answersWithin)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, "version")
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output()
	if version := strings.TrimSpace(string(out)); release.Valid(version) {
		return version
	}
	return ""
}

// Proven is the version that was installed before an update that is not finished, or "" without one. What is installed then
// has not shown yet that it works, so it does not count.
func Proven(work string) string {
	list, _ := Host{Work: work}.kept()
	if release.Valid(list.From) {
		return list.From
	}
	return ""
}
