package update

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// standIn takes the place of the commands that install.sh uses. It keeps a log of them, "starts" a unit by writing down
// what it would run, and can turn off the power in the middle of command number CUT.
const standIn = `#!/bin/sh
name=${0##*/}
PATH=$REAL_PATH
echo "$name $*" >>"$TOP/log"
for last; do :; done
if [ "$(wc -l <"$TOP/log")" -eq "${CUT:-0}" ]; then
  case "$name $1" in
    "install -d") ;;
    cp* | install*) # has made the file, but not written it yet
      if [ -d "$last" ]; then for file; do [ ! -f "$file" ] || : >"$last/${file##*/}"; done; else : >"$last"; fi ;;
  esac
  kill -9 "$SCRIPT"
  exit 1
fi
if [ -n "${FAIL:-}" ]; then case "$name $*" in *"$FAIL"*) exit 1 ;; esac; fi
case $name in
  cp | mv | chmod | rm | sed) exec "$name" "$@" ;;
  tar) cat "$2" ;; # gives one file of it
  install)
    for value; do
      shift
      case ${skip:-}$value in -o | -g) skip=skip ;; skip*) skip= ;; *) set -- "$@" "$value" ;; esac
    done
    exec install "$@" ;;
  id) [ "$1" != -u ] && echo vps || echo 0 ;;
  curl)
    while [ "$1" != -o ]; do shift; done
    echo downloaded >"$2" ;;
  bunzip2) cat "$2" ;;
  swapon) printf '%s' "${SWAP:-}" ;;
  df) case $1 in *fstype) echo "${DISK:-ext4}" ;; *) echo "${SPACE:-100}G" ;; esac ;;
  fallocate) echo swap >"$last" ;;
  sha256sum)
    read -r sum file
    [ "$(cat "$file")" = downloaded ] ;;
  systemctl)
    case $1 in
      daemon-reload) rm -rf "$TOP/loaded" && cp -r "$TOP/etc/systemd/system" "$TOP/loaded" && { cp "$TOP"/run/systemd/system/* "$TOP/loaded/" 2>/dev/null || :; } ;;
      is-active) [ -e "$TOP/running/$last" ] ;;
      show) sed -n "s/^Type=//p" "$TOP/running/$last" ;;
      kill) rm -f "$TOP/running/$last" ;;
      stop | disable) rm -f "$TOP/running/$last" ;;
      start)
        [ ! -e "$TOP/running/$last" ] || exit 0
        cat "$TOP/loaded/$last" >"$TOP/running/$last"
        for file in $(grep -o '/usr/local/[a-z/.-]*' "$TOP/loaded/$last" | sort -u); do cat "$TOP$file"; done >>"$TOP/running/$last" ;;
    esac ;;
esac
`

// installer runs the real install.sh on a VPS that is a folder.
type installer struct {
	t   *testing.T
	top string
}

func newInstaller(t *testing.T) installer {
	in := installer{t, t.TempDir()}
	for _, dir := range []string{"etc/systemd/system", "etc/sudoers.d", "etc/modprobe.d", "usr/local/bin", "sys/module/zfs/parameters", "run/systemd/system", "var/lib", "running", "bin", "new"} {
		if err := os.MkdirAll(filepath.Join(in.top, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range strings.Fields(`cp mv chmod rm sed install sync id curl tar bunzip2 sha256sum systemctl systemd-run flock apt-get
		incus zpool git ssh modprobe getent groupadd useradd usermod runuser visudo ufw swapon df fallocate mkswap choom`) {
		in.write("bin/"+name, standIn)
	}
	here := in.top + "/"
	script, err := os.ReadFile("../../deploy/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	in.write("new/install.sh", "export SCRIPT=$$\n"+strings.NewReplacer(
		"/etc/", here+"etc/", "/usr/local/", here+"usr/local/", "/var/lib/", here+"var/lib/", "/sys/", here+"sys/", "/run/systemd/", here+"run/systemd/").Replace(string(script)))
	in.write("new/vps-control", "new program\n")
	in.write("new/vps-sites", "new web server\n")
	in.write("new/agent-pool.tar", "code of Agent Pool\n")
	units, err := filepath.Glob("../../deploy/*.service")
	if err != nil || len(units) == 0 {
		t.Fatal("no units", err)
	}
	for _, path := range units {
		unit, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		in.write("new/"+filepath.Base(path), string(unit))
	}
	return in
}

func (in installer) write(name, content string) {
	in.t.Helper()
	path := filepath.Join(in.top, name)
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o755)); err != nil {
		in.t.Fatal(err)
	}
}

// run gives the commands that the script has used.
func (in installer) run(step string, env ...string) (commands string, err error) {
	log := filepath.Join(in.top, "log")
	os.Remove(log)
	cmd := exec.Command("sh", filepath.Join(in.top, "new/install.sh"), "vps", step)
	path := os.Getenv("PATH")
	cmd.Env = append([]string{"TOP=" + in.top, "REAL_PATH=" + path, "PATH=" + in.top + "/bin:" + path, "TMPDIR=" + in.t.TempDir()}, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		err = errors.New(err.Error() + ": " + string(out))
	}
	used, _ := os.ReadFile(log)
	return string(used), err
}

// state is every file on the VPS, and what runs there.
func (in installer) state() map[string]string {
	files := map[string]string{}
	for _, dir := range []string{"etc", "usr", "run", "loaded", "running"} {
		filepath.WalkDir(filepath.Join(in.top, dir), func(path string, e fs.DirEntry, err error) error {
			if err == nil && e.Type().IsRegular() {
				content, _ := os.ReadFile(path)
				files[strings.TrimPrefix(path, in.top)] = string(content)
			}
			return nil
		})
	}
	return files
}

func (in installer) goBackTo(state map[string]string) {
	for name := range in.state() {
		os.Remove(in.top + name)
	}
	for name, content := range state {
		in.write(name, content)
	}
}

func (in installer) check(log string, commands ...string) {
	in.t.Helper()
	for _, command := range commands {
		if !strings.Contains("\n"+log, "\n"+command+"\n") {
			in.t.Errorf("%q was not used:\n%s", command, log)
		}
	}
}

func TestInstallTwice(t *testing.T) {
	in := newInstaller(t)
	log, err := in.run("all", "FAIL=getent passwd vps-control-pool") // so there is no such user yet
	if err != nil {
		t.Fatal(err)
	}
	// The folder is there before the first start, for a backup that comes back, and the dashboard may open the page.
	in.check(log, "useradd --system --user-group --no-create-home --shell /usr/sbin/nologin vps-control-pool",
		"install -d -m 700 -o vps-control-pool -g vps-control-pool "+in.top+"/var/lib/vps-control-pool", "usermod -aG vps-control-pool vps")
	if in.state()["/etc/systemd/system/vps-control-pool-erase.service"] == "" {
		t.Error(`"Delete everything" has no unit`)
	}
	// Later than that, deploy.sh looks at the old version.
	if !strings.Contains(log, "--timer-property=AccuracySec=100ms systemctl restart vps-control\n") {
		t.Errorf("the dashboard restarts late:\n%s", log)
	}
	first := in.state()
	for name := range first {
		if strings.HasPrefix(name, "/loaded/") || strings.HasPrefix(name, "/running/") {
			continue
		}
		known := false
		for _, pattern := range systemFiles {
			ok, _ := filepath.Match(pattern, name)
			known = known || ok
		}
		if !known || strings.HasSuffix(name, ".new") {
			t.Errorf("an update cannot put %s back", name)
		}
	}
	// Without the second line, systemd would stop Incus when one of its programs took too much.
	if limit := first["/etc/systemd/system/incus.service.d/vps-control.conf"]; !strings.Contains(limit, "\nMemoryMax=") || !strings.Contains(limit, "\nOOMPolicy=continue\n") {
		t.Errorf("projects can use up the memory through Incus: %q", limit)
	}
	for _, unit := range []string{"firewall", "web", "traffic", "storage", "sites", "pool", "swap", "address"} {
		if first["/running/vps-control-"+unit+".service"] == "" {
			t.Errorf("%s does not run", unit)
		}
	}
	for name, line := range map[string]string{"reclaim.timer": "\nOnCalendar=", "trim.timer": "\nOnCalendar=", "images.socket": "\nListenStream=192.0.2.1:5000\n"} {
		if unit := first["/running/vps-control-"+name]; !strings.Contains(unit, line) || !strings.Contains(unit, "\nWantedBy=") {
			t.Errorf("%s is %q", name, unit)
		}
	}

	log, err = in.run("all")
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(in.state(), first) {
		t.Error("the second time has another result")
	}
	if got := regexp.MustCompile(`systemctl (stop|kill|restart|disable) vps-control-.*`).FindAllString(log, -1); len(got) != 0 {
		t.Errorf("visitors would notice: %q", got)
	}
}

// Whenever the power goes out, no file is half written. Whenever the script is killed, running it again brings the new
// version everywhere.
func TestInstallCutOffAnywhere(t *testing.T) {
	const groups = 8 // at the same time, because each command is a program that starts
	for group := range groups {
		onlyPrograms := group%2 == 1 // are old, and the units stay as they are
		t.Run(strconv.Itoa(group), func(t *testing.T) {
			t.Parallel()
			in := newInstaller(t)
			if _, err := in.run("all"); err != nil {
				t.Fatal(err)
			}
			after, before := in.state(), map[string]string{}
			for name, content := range after {
				before[name] = "# old\n" + content
				// The programs of the units for the firewall, the address and the swap file are a part of Linux, and timers and sockets have none.
				if onlyPrograms && (strings.HasPrefix(name, "/etc/") || strings.HasPrefix(name, "/loaded/") || strings.Contains(name, "firewall") || strings.Contains(name, "swap") || strings.Contains(name, "address") || strings.HasSuffix(name, ".timer") || strings.HasSuffix(name, ".socket")) {
					before[name] = content
				}
			}
			in.goBackTo(before)
			log, err := in.run("all")
			if err != nil {
				t.Fatal(err)
			}
			cuts := 0
			for i, where := range strings.Split(strings.TrimSpace(log), "\n") {
				if name, _, _ := strings.Cut(where, " "); !strings.Contains(" cp mv chmod rm sed install curl tar systemctl ", " "+name+" ") {
					continue // changes nothing
				}
				if cuts++; cuts%(groups/2) != group/2 {
					continue
				}
				in.goBackTo(before)
				if _, err := in.run("all", "CUT="+strconv.Itoa(i+1)); err == nil {
					t.Fatalf("%q was not cut off", where)
				}
				now := in.state()
				for name := range after {
					if !strings.HasPrefix(name, "/loaded/") && !strings.HasPrefix(name, "/running/") && now[name] != before[name] && now[name] != after[name] {
						t.Errorf("cut off at %q: %s is damaged: %.40q", where, name, now[name])
					}
				}
				if _, err := in.run("all"); err != nil {
					t.Fatalf("again after %q: %v", where, err)
				}
				now = in.state()
				for name := range after {
					if now[name] != after[name] {
						t.Errorf("again after %q: %s is still %.40q", where, name, now[name])
					}
				}
			}
			if cuts < 40 {
				t.Errorf("only %d places to cut:\n%s", cuts, log)
			}
		})
	}
}

// A swap file is only for a VPS that has nothing of the kind, and room for it.
func TestSwap(t *testing.T) {
	for name, tc := range map[string]struct {
		env, fstab string
		isMade     bool
	}{
		"none":                  {"", "", true},
		"one of the owner":      {"SWAP=/swap.img", "", false},
		"one that is off":       {"", "/swap.img none swap sw 0 0\n", false},
		"one that was":          {"", "# /swap.img none swap sw 0 0\n/dev/sda1 / ext4 defaults 0 1\n", true},
		"little space":          {"SPACE=23", "", false},
		"another file system":   {"DISK=btrfs", "", false},
		"a disk that is full":   {"FAIL=fallocate", "", false},
		"a file without a sign": {"FAIL=mkswap", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := newInstaller(t)
			in.write("etc/fstab", tc.fstab)
			for range 2 {
				if _, err := in.run("all", tc.env); err != nil {
					t.Fatal(err)
				}
				found, _ := filepath.Glob(filepath.Join(in.top, "var/lib/vps-control-swap/*"))
				if isMade := len(found) == 1 && filepath.Base(found[0]) == "file"; isMade != tc.isMade || !isMade && len(found) != 0 {
					t.Errorf("%q", found)
				}
			}
		})
	}
}

// An update from before version 1.1.0, or from before the protection, does not cut off the visitors of websites.
func TestInstallLeavesTheTunnelAlone(t *testing.T) {
	const name = "/etc/systemd/system/vps-control-web.service"
	in := newInstaller(t)
	if _, err := in.run("all"); err != nil {
		t.Fatal(err)
	}
	after := in.state()
	old := regexp.MustCompile(`(?m)^(SupplementaryGroups|OOMScoreAdjust|MemorySwapMax)=.*\n`).ReplaceAllString(after[name], "")
	for change, isFelt := range map[string]bool{"": false, "# something else\n": true} {
		in.goBackTo(after)
		in.write(name, change+old)
		log, err := in.run("all")
		if err != nil {
			t.Fatal(err)
		}
		if old == after[name] || in.state()[name] != after[name] || in.state()["/loaded/vps-control-web.service"] != after[name] {
			t.Error("the unit is not the new one")
		}
		if got := regexp.MustCompile(`systemctl (stop|kill|restart) vps-control-web`).MatchString(log); got != isFelt {
			t.Errorf("after %q, visitors notice: %v", change, got)
		}
	}
}

// An update goes back when the script fails. A unit that does not start is something else: the rest works without it.
func TestInstallFailsWithoutAUnit(t *testing.T) {
	in := newInstaller(t)
	for what, works := range map[string]bool{
		"/new/vps-control-sites.service":          false,
		"/new/vps-control-traffic.service":        false,
		"/new/vps-control-web.service":            false,
		"/new/vps-control-storage.service":        false,
		"/new/vps-control-pool.service":           false,
		"systemctl start vps-control-web.service": true,
		// Visitors then go to the projects as before.
		"systemctl start vps-control-traffic.service": true,
		// For example with a damaged agent-pool.tar.
		"systemctl start vps-control-pool.service": true,
	} {
		in.goBackTo(nil)
		if _, err := in.run("all", "FAIL="+what); (err == nil) != works {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// Agent Pool is a part that can be missing: the download of its Node.js, or all of it.
func TestInstallWithoutAgentPool(t *testing.T) {
	const program, code, unit = "/usr/local/lib/vps-control/node", "/usr/local/lib/vps-control/agent-pool.tar", "/etc/systemd/system/vps-control-pool.service"
	in := newInstaller(t)
	for _, step := range []string{"curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1000 --speed-time 60 -o " + in.top + program, "tar -xOf"} {
		in.goBackTo(nil)
		if _, err := in.run("all", "FAIL="+step); err != nil {
			t.Errorf("the VPS is not installed when %q fails: %v", step, err)
		}
		state := in.state()
		for name := range state {
			if strings.HasPrefix(name, program) {
				t.Errorf("%s is there after %q failed", name, step)
			}
		}
		if state[code] == "" || state[unit] == "" {
			t.Error("the next run would have to do more than get Node.js")
		}
		if _, err := in.run("all"); err != nil || in.state()[program] == "" {
			t.Errorf("Node.js is not there after the next run: %v", err)
		}
	}

	// A release that was built without the folder takes it away from a VPS that has it, and a new VPS never gets it.
	if err := os.Remove(filepath.Join(in.top, "new/agent-pool.tar")); err != nil {
		t.Fatal(err)
	}
	for _, before := range []map[string]string{in.state(), nil} {
		in.goBackTo(before)
		log, err := in.run("all")
		if err != nil {
			t.Fatal(err)
		}
		for name := range in.state() {
			if !strings.HasPrefix(name, "/loaded/") && (name == program || name == code || strings.Contains(name, "pool")) {
				t.Errorf("%s is still there", name)
			}
		}
		if strings.Contains(log, "nodejs.org") {
			t.Errorf("it gets what nobody needs:\n%s", log)
		}
		if strings.Contains(log, "var/lib/vps-control-pool") {
			t.Errorf("it touches the accounts:\n%s", log)
		}
	}
}

// Agent Pool has two programs, and a new one of either is only in use after a restart.
func TestInstallRestartsAgentPool(t *testing.T) {
	in := newInstaller(t)
	if _, err := in.run("all"); err != nil {
		t.Fatal(err)
	}
	after := in.state()
	for _, program := range []string{"/usr/local/lib/vps-control/node", "/usr/local/lib/vps-control/agent-pool.tar"} {
		before := maps.Clone(after)
		before[program] = "old"
		before["/running/vps-control-pool.service"] = "with the old " + program
		in.goBackTo(before)
		if _, err := in.run("all"); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(in.state(), after) {
			t.Errorf("the old %s still runs", program)
		}
	}
}

// Visitors of static sites notice nothing: the old server ends only when another one answers.
func TestInstallChangesTheServerForSitesWithoutAGap(t *testing.T) {
	const running = "/running/vps-control-sites.service"
	in := newInstaller(t)
	if _, err := in.run("all"); err != nil {
		t.Fatal(err)
	}
	after := in.state()
	for name, isOld := range map[string]bool{"from version 1.0.0": true, "a new program": false} {
		before := maps.Clone(after)
		before["/usr/local/lib/vps-control/vps-sites"] = "old"
		if isOld { // its unit had no Type, and its program was the one of the dashboard
			before[running] = strings.Replace(after[running], "Type=notify\n", "", 1)
			before["/etc/systemd/system/vps-control-sites.service"] = before[running]
			delete(before, "/usr/local/lib/vps-control/vps-sites")
		}
		in.goBackTo(before)
		log, err := in.run("parts") // while the dashboard still runs
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(in.state(), after) {
			t.Errorf("%s: another result than a new installation", name)
		}
		got := regexp.MustCompile(`systemctl (?:start|stop|kill) .*vps-control-sites.*`).FindAllString(log, -1)
		want := []string{"systemctl start vps-control-sites-next.service", "systemctl stop vps-control-sites.service", "systemctl start vps-control-sites.service", "systemctl stop vps-control-sites-next.service"}
		if isOld { // stopped as usual, it deletes the sockets of the new one
			want = slices.Insert(want, 1, "systemctl kill -s KILL vps-control-sites.service")
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The same for the visitors of projects, who come through the proxy that counts them.
func TestInstallChangesTheProxyWithoutAGap(t *testing.T) {
	in := newInstaller(t)
	if _, err := in.run("all"); err != nil {
		t.Fatal(err)
	}
	after := in.state()
	before := maps.Clone(after)
	before["/usr/local/lib/vps-control/vps-traffic"] = "old"
	in.goBackTo(before)
	log, err := in.run("parts")
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(in.state(), after) {
		t.Error("another result than a new installation")
	}
	got := regexp.MustCompile(`systemctl (?:start|stop|kill|restart) .*`).FindAllString(log, -1)
	got = slices.DeleteFunc(got, func(line string) bool {
		return !strings.Contains(line, "traffic") && !strings.Contains(line, "sites") && !strings.Contains(line, "control-web")
	})
	want := []string{"systemctl start vps-control-traffic-next.service", "systemctl stop vps-control-traffic.service", "systemctl start vps-control-traffic.service", "systemctl stop vps-control-traffic-next.service",
		"systemctl start vps-control-web.service", "systemctl start vps-control-sites.service"}
	if !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	// The second server has to be the proxy too, and not the one for sites.
	if !strings.Contains(log, `s|^ExecStart=[^ ]*|`) || !strings.Contains(after["/running/vps-control-traffic.service"], "/vps-traffic traffic") {
		t.Error("the proxy is started as something else")
	}
}

// systemd deletes the folder of a unit in /run when the unit stops, with everything that another one has in there.
func TestUnitsShareNoRuntimeDirectory(t *testing.T) {
	units, err := filepath.Glob("../../deploy/*.service")
	if err != nil {
		t.Fatal(err)
	}
	owner := map[string]string{}
	for _, path := range units {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range regexp.MustCompile(`(?m)^RuntimeDirectory=(.*)$`).FindAllStringSubmatch(string(text), -1) {
			for _, folder := range strings.Fields(line[1]) {
				if owner[folder] != "" {
					t.Errorf("%s and %s share /run/%s", owner[folder], filepath.Base(path), folder)
				}
				owner[folder] = filepath.Base(path)
			}
		}
	}
	if owner["vps-control-pool"] != "vps-control-pool.service" {
		t.Errorf("the sockets of Agent Pool belong to %q", owner["vps-control-pool"])
	}
}

// The dashboard follows a link in the place of a socket, and it may open the socket of Docker. So the services that have
// a socket for it must not be able to make one.
func TestServicesCannotMakeLinks(t *testing.T) {
	for _, name := range []string{"pool", "sites", "storage", "traffic"} {
		text, err := os.ReadFile("../../deploy/vps-control-" + name + ".service")
		if err != nil {
			t.Fatal(err)
		}
		// The first line says what is allowed, and "~" takes something away from it. A later line without "~" could give it back.
		lines := regexp.MustCompile(`(?m)^SystemCallFilter=(.*)$`).FindAllStringSubmatch(string(text), -1)
		if len(lines) != 2 || lines[0][1] != "@system-service" || !strings.HasPrefix(lines[1][1], "~") {
			t.Fatalf("%s: the filter is not a list of what is allowed and one of what is not: %q", name, lines)
		}
		refused := strings.Fields(lines[1][1][1:])
		for _, call := range []string{"symlink", "symlinkat", "@aio"} { // @aio has io_uring, which does it without the other two
			if !slices.Contains(refused, call) {
				t.Errorf("%s: %s is allowed", name, call)
			}
		}
		if !strings.Contains(string(text), "\nSystemCallErrorNumber=EPERM\n") {
			t.Errorf("%s: a refused call kills the program", name)
		}
	}
}

// Agent Pool starts with the VPS, but only when it is on and can run. What deletes its data must fail while it is on,
// because the dashboard reads the result: with a condition, systemd would say that all went well.
func TestAgentPoolRunsOnlyWhenItIsOn(t *testing.T) {
	for name, lines := range map[string][]string{
		"vps-control-pool.service": {
			"ConditionPathExists=/var/lib/vps-control/pool.on",
			"ConditionFileIsExecutable=/usr/local/lib/vps-control/node",
			"WantedBy=multi-user.target",
		},
		"vps-control-pool-erase.service": {
			"AssertPathExists=!/var/lib/vps-control/pool.on",
			"Conflicts=vps-control-pool.service",
			"After=vps-control-pool.service",
			"User=vps-control-pool",
		},
	} {
		text, err := os.ReadFile("../../deploy/" + name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range lines {
			if !strings.Contains(string(text), "\n"+line+"\n") {
				t.Errorf("%s has no line %s", name, line)
			}
		}
	}
}

// On a PC that is the VPS itself, ZFS can also be for disks of its owner.
func TestCacheOfOtherDisks(t *testing.T) {
	const ours, limit = "/etc/modprobe.d/vps-control.conf", "sys/module/zfs/parameters/zfs_arc_max"
	for name, tc := range map[string]struct {
		pools, own string
		isOurs     bool
	}{
		"none":              {pools: "", isOurs: true},
		"only ours":         {pools: "projects\\n", isOurs: true},
		"one of the owner":  {pools: "tank\\nprojects\\n"},
		"a file of his own": {own: "options zfs zfs_arc_max=5\n"},
	} {
		in := newInstaller(t)
		in.write("bin/zpool", "#!/bin/sh\nprintf '"+tc.pools+"'\n")
		in.write(limit, "7\n")
		if tc.own != "" {
			in.write("etc/modprobe.d/zfs.conf", tc.own)
		}
		for range 2 {
			if _, err := in.run("all"); err != nil {
				t.Fatal(err)
			}
			now, _ := os.ReadFile(filepath.Join(in.top, limit))
			if hasFile := in.state()[ours] != ""; hasFile != tc.isOurs || (string(now) == "7\n") == tc.isOurs {
				t.Errorf("%s: our file %v, the limit is %s", name, hasFile, now)
			}
		}
	}
}
