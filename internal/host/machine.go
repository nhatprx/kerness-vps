package host

// Machine is how busy the computer that runs the VPS is. The agent sends it every few seconds.
type Machine struct {
	CPU         float64  `json:"cpu"` // percent
	MemTotal    uint64   `json:"memTotal"`
	MemUsed     uint64   `json:"memUsed"`     // includes what the VPS holds
	Temperature *float64 `json:"temperature"` // degrees Celsius; null when nobody knows
	// TemperatureOf says what is that warm. Agents before 1.0.1 leave it out, and then it can be anything, such as the mainboard.
	TemperatureOf string `json:"temperatureOf,omitempty"`
	NoTemperature string `json:"noTemperature,omitempty"` // why there is none, one of the words below
	Disks         []Disk `json:"disks"`
}

const (
	OfCPU = "cpu"

	NotOn        = "off"         // on Windows somebody has to turn it on
	NotSupported = "unsupported" // this kind of CPU
	NotRead      = "failed"      // it is on, and does not work
	NotReported  = "unknown"     // the system does not say it
)

// SetTemperature takes the temperature of the CPU, or why there is none.
func (m *Machine) SetTemperature(celsius *float64, why string) {
	if celsius == nil {
		m.Temperature, m.TemperatureOf, m.NoTemperature = nil, "", why
		return
	}
	m.Temperature, m.TemperatureOf, m.NoTemperature = celsius, OfCPU, ""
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

// Hottest picks the highest believable value, in degrees Celsius. Boards often report sensors that do not exist.
func Hottest(celsius []float64) *float64 {
	var hottest *float64
	for _, c := range celsius {
		if c > 0 && c < 125 && (hottest == nil || c > *hottest) {
			hottest = &c
		}
	}
	return hottest
}
