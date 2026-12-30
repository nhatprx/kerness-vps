package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"vps-control/internal/host"
)

func fake(t *testing.T, files map[string]string) *sensors {
	t.Helper()
	root := t.TempDir()
	for path, text := range files {
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &sensors{root: root, statfs: fakeDisk}
}

// fakeDisk is not about the folder of the test, which is in memory on many computers.
func fakeDisk(path string, disk *unix.Statfs_t) error {
	*disk = unix.Statfs_t{Type: unix.EXT4_SUPER_MAGIC, Bsize: 4096, Blocks: 100, Bfree: 60}
	if filepath.Base(path) == "home" {
		disk.Type = unix.TMPFS_MAGIC
	}
	_, err := os.Stat(path)
	return err
}

func TestSensors(t *testing.T) {
	s := fake(t, map[string]string{
		"proc/stat":                          "cpu  100 0 100 700 100 0 0 0 50 0\ncpu0 1 1 1 1\nintr 5\n",
		"proc/meminfo":                       "MemTotal:       16000000 kB\nMemFree:          100000 kB\nMemAvailable:   12000000 kB\n",
		"sys/class/hwmon/hwmon1/name":        "coretemp\n",
		"sys/class/hwmon/hwmon1/temp1_label": "Package id 0\n",
		"sys/class/hwmon/hwmon1/temp1_input": "63500\n",
		"proc/self/mountinfo": `22 1 259:2 / / rw,relatime shared:1 - ext4 /dev/nvme0n1p2 rw
23 22 0:20 / /proc rw - proc proc rw
24 22 259:1 / /boot/efi rw - vfat /dev/nvme0n1p1 rw
25 22 259:3 / /boot rw - ext4 /dev/nvme0n1p3 rw
26 22 259:2 /var/lib/x /var/lib/docker/x rw - ext4 /dev/nvme0n1p2 rw
27 22 7:0 / /snap/core/1 ro - squashfs /dev/loop0 ro
28 22 8:1 / /mnt/my\040disk rw shared:5 - ext4 /dev/sda1 rw
29 22 0:50 / /tank/a/b rw - zfs tank/a/b rw
30 22 0:49 / /tank rw - zfs tank rw
31 22 8:2 / /home rw - ext4 /dev/sda2 rw
32 22 8:3 / /gone rw - ext4 /dev/sda3 rw
broken line
`,
	})
	for _, folder := range []string{"mnt/my disk", "tank", "home"} {
		if err := os.MkdirAll(filepath.Join(s.root, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m, err := s.Read()
	if err != nil {
		t.Fatal(err)
	}
	if m.CPU != 20 || m.MemTotal != 16000000<<10 || m.MemUsed != 4000000<<10 {
		t.Errorf("%+v", m)
	}
	if m.Temperature == nil || math.Abs(*m.Temperature-63.5) > 0.01 {
		t.Errorf("temperature %v", m.Temperature)
	}
	var names []string
	for _, disk := range m.Disks {
		names = append(names, disk.Name)
		if disk.Total != 100*4096 || disk.Used != 40*4096 {
			t.Errorf("%+v", disk)
		}
	}
	if len(names) != 3 || names[0] != "/" || names[1] != "/mnt/my disk" || names[2] != "/tank" {
		t.Errorf("%q", names)
	}

	// The next reading is only about the time since this one.
	if err := os.WriteFile(filepath.Join(s.root, "proc/stat"), []byte("cpu  175 0 100 725 100 0 0 0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Read(); m.CPU != 75 {
		t.Errorf("CPU %v", m.CPU)
	}
}

func TestSensorsThatAreNotThere(t *testing.T) {
	m, err := fake(t, nil).Read()
	if err == nil || m.Temperature != nil || m.Disks == nil { // the page wants a list
		t.Errorf("%+v, %v", m, err)
	}
	if m, err := newSensors().Read(); err != nil || m.MemTotal == 0 {
		t.Errorf("this computer: %+v, %v", m, err)
	}
}

func TestTemperatureOfTheCPU(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string // below sys/class
		want  float64           // 0 means that nobody knows
	}{
		"Intel, next to a hotter disk": {map[string]string{
			"hwmon/hwmon0/name": "nvme", "hwmon/hwmon0/temp1_input": "81000",
			"hwmon/hwmon1/name": "acpitz", "hwmon/hwmon1/temp1_input": "27800",
			"hwmon/hwmon2/name": "coretemp", "hwmon/hwmon2/temp1_label": "Package id 0", "hwmon/hwmon2/temp1_input": "47000",
			"hwmon/hwmon2/temp2_label": "Core 0", "hwmon/hwmon2/temp2_input": "49000",
		}, 47},
		"two CPUs": {map[string]string{
			"hwmon/hwmon1/name": "coretemp", "hwmon/hwmon1/temp1_label": "Package id 0", "hwmon/hwmon1/temp1_input": "47000",
			"hwmon/hwmon2/name": "coretemp", "hwmon/hwmon2/temp1_label": "Package id 1", "hwmon/hwmon2/temp1_input": "52000",
		}, 52},
		"only cores": {map[string]string{
			"hwmon/hwmon1/name": "coretemp", "hwmon/hwmon1/temp2_label": "Core 0", "hwmon/hwmon1/temp2_input": "47000",
			"hwmon/hwmon1/temp3_label": "Core 1", "hwmon/hwmon1/temp3_input": "48000",
		}, 48},
		"AMD with a number for the fan": {map[string]string{
			"hwmon/hwmon1/name": "k10temp", "hwmon/hwmon1/temp1_label": "Tctl", "hwmon/hwmon1/temp1_input": "70000",
			"hwmon/hwmon1/temp2_label": "Tdie", "hwmon/hwmon1/temp2_input": "50000",
		}, 50},
		"AMD": {map[string]string{
			"hwmon/hwmon1/name": "k10temp", "hwmon/hwmon1/temp1_label": "Tctl", "hwmon/hwmon1/temp1_input": "50125",
			"hwmon/hwmon1/temp3_label": "Tccd1", "hwmon/hwmon1/temp3_input": "60000",
		}, 50.125},
		"zenpower": {map[string]string{"hwmon/hwmon1/name": "zenpower", "hwmon/hwmon1/temp1_label": "Tdie", "hwmon/hwmon1/temp1_input": "50000"}, 50},
		"ARM":      {map[string]string{"hwmon/hwmon1/name": "cpu_thermal", "hwmon/hwmon1/temp1_input": "50000"}, 50},
		"only a zone": {map[string]string{
			"thermal/thermal_zone0/type": "acpitz", "thermal/thermal_zone0/temp": "80000",
			"thermal/thermal_zone1/type": "x86_pkg_temp", "thermal/thermal_zone1/temp": "50000",
		}, 50},
		"a zone on ARM": {map[string]string{"thermal/thermal_zone0/type": "cpu-thermal", "thermal/thermal_zone0/temp": "50000"}, 50},
		"no sensor of a CPU": {map[string]string{
			"thermal/thermal_zone0/type": "acpitz", "thermal/thermal_zone0/temp": "27800", "hwmon/hwmon0/name": "nvme", "hwmon/hwmon0/temp1_input": "41000",
		}, 0},
		"a broken one": {map[string]string{"hwmon/hwmon1/name": "coretemp", "hwmon/hwmon1/temp1_input": "x", "hwmon/hwmon1/temp2_input": "-128000"}, 0},
	} {
		files := map[string]string{}
		for path, text := range tc.files {
			files["sys/class/"+path] = text + "\n"
		}
		m, _ := fake(t, files).Read()
		if tc.want == 0 {
			if m.Temperature != nil || m.TemperatureOf != "" || m.NoTemperature != host.NotReported {
				t.Errorf("%s: %+v", name, m)
			}
		} else if m.Temperature == nil || *m.Temperature != tc.want || m.TemperatureOf != host.OfCPU || m.NoTemperature != "" {
			t.Errorf("%s: %+v", name, m)
		}
	}
}
