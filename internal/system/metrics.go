package system

import (
	"errors"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"vps-control/internal/disk"
)

type Metrics struct {
	Hostname string    `json:"hostname"`
	OS       string    `json:"os"`
	CPU      float64   `json:"cpu"`
	Cores    int       `json:"cores"`
	Load     []float64 `json:"load"`
	// MemTotal is what the VPS has now. It can grow to MemCeiling, when the computer that runs it has that much to spare.
	MemTotal   uint64 `json:"memTotal"`
	MemCeiling uint64 `json:"memCeiling"`
	MemUsed    uint64 `json:"memUsed"` // without what Linux can take back at once
	// MemWaiting is the part of the last minute, in percent, in which nothing went on because memory was missing.
	MemWaiting float64 `json:"memWaiting"`
	OOMKills   uint64  `json:"oomKills"` // programs that Linux ended since the start because memory was missing
	SwapTotal  uint64  `json:"swapTotal"`
	SwapUsed   uint64  `json:"swapUsed"`
	DiskTotal  uint64  `json:"diskTotal"`
	DiskUsed   uint64  `json:"diskUsed"`
	RX         float64 `json:"rx"`
	TX         float64 `json:"tx"`
	UptimeSec  int64   `json:"uptimeSec"`
}

func (m Metrics) MemPercent() float64  { return percent(m.MemUsed, m.MemTotal) }
func (m Metrics) SwapPercent() float64 { return percent(m.SwapUsed, m.SwapTotal) }

// CanGrow says whether the VPS can get noticeably more memory than it has.
func (m Metrics) CanGrow() bool        { return m.MemCeiling > m.MemTotal+m.MemTotal/20 }
func (m Metrics) DiskPercent() float64 { return percent(m.DiskUsed, m.DiskTotal) }

func percent(used, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return float64(used) / float64(total) * 100
}

// counters only ever grow; rates come from the difference between two readings.
type counters struct {
	at                  time.Time
	busy, total, rx, tx uint64
}

func (m *Machine) Metrics() (Metrics, error) {
	var files [5]string
	var errs []error
	for i, path := range []string{"/proc/stat", "/proc/meminfo", "/proc/loadavg", "/proc/uptime", "/proc/net/dev"} {
		raw, err := os.ReadFile(path)
		files[i], errs = string(raw), append(errs, err)
	}
	space, err := disk.Of("/")
	errs = append(errs, err)
	if err := errors.Join(errs...); err != nil {
		return Metrics{}, err
	}

	now := counters{at: time.Now()}
	now.busy, now.total = parseCPU(files[0])
	now.rx, now.tx = parseNetwork(files[4])

	out := parseMemory(files[1])
	out.MemCeiling = max(out.MemTotal, m.ceiling())
	out.MemUsed -= min(out.MemUsed, zfsCache(readable("/proc/spl/kstat/zfs/arcstats")))
	out.MemWaiting = parseWaiting(readable("/proc/pressure/memory"))
	out.OOMKills = parseCounter(readable("/proc/vmstat"), "oom_kill")
	out.Hostname, _ = os.Hostname()
	out.OS = osName()
	out.Cores = runtime.NumCPU()
	out.Load = parseFloats(files[2], 3)
	if up := parseFloats(files[3], 1); len(up) == 1 {
		out.UptimeSec = int64(up[0])
	}
	out.DiskUsed = space.Used
	out.DiskTotal = space.Used + space.Available

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.prev != nil {
		out.CPU, out.RX, out.TX = rates(*m.prev, now)
	}
	m.prev = &now
	return out, nil
}

// readable is for what not every Linux has.
func readable(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

// zfsCache is what ZFS gives back when others need it. Linux does not count that as free.
func zfsCache(stats string) uint64 {
	kept := map[string]uint64{}
	for line := range strings.Lines(stats) {
		if f := strings.Fields(line); len(f) == 3 && (f[0] == "size" || f[0] == "c_min") {
			kept[f[0]], _ = strconv.ParseUint(f[2], 10, 64)
		}
	}
	return kept["size"] - min(kept["c_min"], kept["size"])
}

func parseWaiting(pressure string) float64 {
	for line := range strings.Lines(pressure) {
		if rest, ok := strings.CutPrefix(line, "full "); ok {
			for _, f := range strings.Fields(rest) {
				if value, ok := strings.CutPrefix(f, "avg60="); ok {
					v, _ := strconv.ParseFloat(value, 64)
					return v
				}
			}
		}
	}
	return 0
}

// parseCounter reads one line of a file with a name and a number in each.
func parseCounter(text, name string) uint64 {
	for line := range strings.Lines(text) {
		if f := strings.Fields(line); len(f) == 2 && f[0] == name {
			v, _ := strconv.ParseUint(f[1], 10, 64)
			return v
		}
	}
	return 0
}

// MemoryTotal is the most memory, in bytes, that this machine can have.
func (m *Machine) MemoryTotal() uint64 {
	return max(m.MemoryNow(), m.ceiling())
}

// MemoryNow is the memory, in bytes, that this machine has at this moment. Windows may have taken some of it back.
func (*Machine) MemoryNow() uint64 {
	raw, _ := os.ReadFile("/proc/meminfo") // always there on Linux
	return parseMemory(string(raw)).MemTotal
}

func rates(prev, now counters) (cpu, rx, tx float64) {
	if now.total > prev.total && now.busy >= prev.busy {
		cpu = min(100, float64(now.busy-prev.busy)/float64(now.total-prev.total)*100)
	}
	seconds := now.at.Sub(prev.at).Seconds()
	rate := func(a, b uint64) float64 {
		if seconds <= 0 || b < a { // an interface disappeared and took its counter with it
			return 0
		}
		return float64(b-a) / seconds
	}
	return cpu, rate(prev.rx, now.rx), rate(prev.tx, now.tx)
}

func parseCPU(stat string) (busy, total uint64) {
	line, _, _ := strings.Cut(stat, "\n")
	fields := strings.Fields(line)
	// cpu user nice system idle iowait irq softirq steal; guest time is already part of user.
	for i := 1; i < len(fields) && i <= 8; i++ {
		v, _ := strconv.ParseUint(fields[i], 10, 64)
		total += v
		if i != 4 && i != 5 {
			busy += v
		}
	}
	return busy, total
}

func parseMemory(meminfo string) Metrics {
	kb := map[string]uint64{}
	for line := range strings.Lines(meminfo) {
		key, rest, _ := strings.Cut(line, ":")
		if f := strings.Fields(rest); len(f) > 0 {
			kb[key], _ = strconv.ParseUint(f[0], 10, 64)
		}
	}
	used := func(total, free string) uint64 { return (kb[total] - min(kb[free], kb[total])) * 1024 }
	return Metrics{
		MemTotal: kb["MemTotal"] * 1024, MemUsed: used("MemTotal", "MemAvailable"),
		SwapTotal: kb["SwapTotal"] * 1024, SwapUsed: used("SwapTotal", "SwapFree"),
	}
}

// Loopback and container plumbing are skipped, otherwise the same traffic is counted several times.
var virtualInterface = regexp.MustCompile(`^(lo|docker|br-|veth|vc-|tailscale|virbr|cni|flannel)`)

func parseNetwork(dev string) (rx, tx uint64) {
	for line := range strings.Lines(dev) {
		name, rest, ok := strings.Cut(line, ":")
		f := strings.Fields(rest)
		if !ok || len(f) < 9 || virtualInterface.MatchString(strings.TrimSpace(name)) {
			continue
		}
		r, _ := strconv.ParseUint(f[0], 10, 64)
		t, _ := strconv.ParseUint(f[8], 10, 64)
		rx, tx = rx+r, tx+t
	}
	return rx, tx
}

func parseFloats(s string, n int) []float64 {
	out := []float64{}
	for _, f := range strings.Fields(s)[:min(n, len(strings.Fields(s)))] {
		v, _ := strconv.ParseFloat(f, 64)
		out = append(out, v)
	}
	return out
}

func osName() string {
	raw, _ := os.ReadFile("/etc/os-release")
	for line := range strings.Lines(string(raw)) {
		if v, ok := strings.CutPrefix(line, "PRETTY_NAME="); ok {
			return strings.Trim(strings.TrimSpace(v), `"`)
		}
	}
	return "Linux"
}
