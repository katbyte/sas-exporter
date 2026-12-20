package cli

import (
	"fmt"
	"os"

	"github.com/katbyte/sas-exporter/lib/devices"
	"github.com/katbyte/sas-exporter/lib/poll"
	"github.com/katbyte/sas-exporter/lib/skip"
	"github.com/katbyte/sas-exporter/lib/sysfs"
)

// connect makes what asks the kernel about its SAS cards: a reader of the /sys it is told, which asks the hardware itself, through the device
// files it is told, for all it was not told to leave out. A /sys that is not there is said now, since a machine with no card looks the same from then on.
func connect(from source) (poll.Kernel, error) {
	info, err := os.Stat(from.sysfs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", from.sysfs)
	}

	var ask sysfs.Devices
	if !from.skip.Has(skip.EnclosureSensors) {
		ask.Diagnostic = devices.Dir(from.dev).Diagnostic
	}
	if !from.skip.Has(skip.CardSensors) {
		ask.CardPage = devices.Dir(from.dev).CardPage
	}
	if !from.skip.Has(skip.DevicePower) || !from.skip.Has(skip.DeviceProgress) {
		ask.Sense = devices.Dir(from.dev).Sense
	}
	if from.skip.Any(skip.DiskPages) {
		ask.Command = devices.Dir(from.dev).Command
	}
	if from.skip.Any(skip.ExpanderQuestions) {
		ask.SMP = devices.Dir(from.dev).SMP
	}

	return sysfs.New(from.sysfs, ask).Skipping(from.skip), nil
}
