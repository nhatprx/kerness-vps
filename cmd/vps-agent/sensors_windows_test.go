package main

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"vps-control/internal/host"
	"vps-control/internal/temperature"
)

func TestTemperatureOfTheCPU(t *testing.T) {
	board := temperature.Board{Root: registry.CURRENT_USER, Path: fmt.Sprintf(`Software\vps-control-test-%d-%d`, os.Getpid(), time.Now().UnixNano())}
	t.Cleanup(func() { _ = board.Clear() })
	intel := temperature.CPU{Vendor: "GenuineIntel", Family: 6}
	for name, tc := range map[string]struct {
		cpu     temperature.CPU
		reading string // on the board
		want    float64
		why     string
	}{
		"nobody has turned it on": {intel, "", 0, host.NotOn},
		"another CPU":             {temperature.CPU{}, "", 0, host.NotSupported},
		"it works":                {intel, fmt.Sprintf(`{"at":%d,"celsius":47}`, temperature.Now()), 47, ""},
		"it does not work":        {intel, fmt.Sprintf(`{"at":%d,"problem":"no driver"}`, temperature.Now()), 0, host.NotRead},
		"it has stopped":          {intel, fmt.Sprintf(`{"at":%d,"celsius":47}`, temperature.Now()-60_000), 0, host.NotOn},
	} {
		_ = board.Clear()
		if tc.reading != "" {
			key, _, err := registry.CreateKey(board.Root, board.Path, registry.SET_VALUE)
			if err != nil {
				t.Fatal(err)
			}
			err = key.SetStringValue("Reading", tc.reading)
			key.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
		m, err := (&sensors{board: board, cpuInfo: tc.cpu}).Read()
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == 0 && (m.Temperature != nil || m.TemperatureOf != "") || tc.want != 0 && (m.Temperature == nil || *m.Temperature != tc.want || m.TemperatureOf != host.OfCPU) || m.NoTemperature != tc.why {
			t.Errorf("%s: %+v", name, m)
		}
	}
}
