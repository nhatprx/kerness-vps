package host

// Machine is how busy the computer that runs the VPS is. The agent sends it every few seconds.
type Machine struct {
	CPU         float64  `json:"cpu"` // percent
	MemTotal    uint64   `json:"memTotal"`
	MemUsed     uint64   `json:"memUsed"`     // includes what the VPS holds
	Temperature *float64 `json:"temperature"` // degrees Celsius; null when the system does not know
	Disks       []Disk   `json:"disks"`
}

type Disk struct {
	Name  string `json:"name"`
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
}

// CPUPercent turns the idle and total CPU time of a period into a load.
func CPUPercent(idle, total uint64) float64 {
	if total == 0 || idle > total {
		return 0
	}
	return float64(total-idle) / float64(total) * 100
}

// Hottest picks the highest believable sensor value, in degrees Celsius. Boards often report sensors that do not exist.
func Hottest(tenthsOfKelvin []float64) *float64 {
	var hottest *float64
	for _, t := range tenthsOfKelvin {
		celsius := t/10 - 273.15
		if celsius > 0 && celsius < 125 && (hottest == nil || celsius > *hottest) {
			hottest = &celsius
		}
	}
	return hottest
}
