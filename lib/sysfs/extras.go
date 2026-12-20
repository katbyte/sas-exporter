package sysfs

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/katbyte/sas-exporter/lib/mpt"
	"github.com/katbyte/sas-exporter/lib/poll"
	"github.com/katbyte/sas-exporter/lib/ses"
	"github.com/katbyte/sas-exporter/lib/skip"
)

// pcieFiles is the files the kernel keeps a card's counts of errors on its link to the machine in, by how bad it files each kind under.
var pcieFiles = []struct{ file, severity string }{{"aer_dev_correctable", "correctable"}, {"aer_dev_nonfatal", "nonfatal"}, {"aer_dev_fatal", "fatal"}}

// pcieErrors is the errors a card has counted on its link to the machine, from the directory the kernel keeps beside the card. Each file is a
// line for each kind, its name and its count, and a total, which is left out as the sum of the rest. A kernel that keeps no counts has no files.
func (k *Kernel) pcieErrors(dir string) ([]poll.PCIeError, error) {
	var out []poll.PCIeError
	for _, f := range pcieFiles {
		raw, err := k.read(filepath.Join(dir, f.file))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}

		for line := range strings.Lines(string(raw)) {
			name, count, found := strings.Cut(strings.TrimSpace(line), " ")
			n, err := strconv.ParseUint(strings.TrimSpace(count), 10, 64)
			if !found || err != nil || strings.HasPrefix(name, "TOTAL_") {
				continue
			}

			out = append(out, poll.PCIeError{Severity: f.severity, Name: name, Count: n})
		}
	}

	return out, nil
}

// sectorSize is the size the kernel counts a disk's size in, whatever the disk's own blocks are.
const sectorSize = 512

// details reads what the kernel says of a disk's size, speed, blocks and caches, the disk being the kernel's device at dir and named disk.
func (k *Kernel) details(dir, disk string, device *poll.Device) error {
	if disk != "" {
		block := attrs{k: k, dir: filepath.Join(dir, blockDir, disk)}
		if sectors := block.count("size"); sectors != nil {
			device.Size = new(*sectors * sectorSize)
		}

		queue := attrs{k: k, dir: filepath.Join(block.dir, "queue")}
		device.LogicalBlock, device.PhysicalBlock = queue.count("logical_block_size"), queue.count("physical_block_size")
		if err := errors.Join(block.err, queue.err); err != nil {
			return err
		}
	}

	// the page that says how fast the platters turn is not text, and gives 1 for a disk with none
	if page, err := k.read(filepath.Join(dir, "vpd_pgb1")); err == nil && len(page) >= 6 {
		switch rpm := uint64(binary.BigEndian.Uint16(page[4:])); rpm {
		case 0:
		case 1:
			device.RPM = new(uint64(0))
		default:
			device.RPM = &rpm
		}
	}

	// a disk's caches are said as one phrase: write back, write through, none, or write back with the read cache off
	if caches, err := k.text(dir, "scsi_disk", filepath.Base(dir), "cache_type"); err == nil && caches != "" {
		device.WriteCache = new(strings.HasPrefix(caches, "write back"))
		device.ReadCache = new(caches != "none" && !strings.Contains(caches, "no read"))
	}

	return nil
}

// sensors asks a card for what its other temperature sensors read, and for the temperatures it warns at for each, which it says once and is not
// asked for again. A card with no such page has none.
func (c card) sensors(ctx context.Context) ([]poll.SensorReading, []poll.TemperatureLimit, error) {
	c.k.mu.Lock()
	limits, asked := c.k.cardLimits[c.hba]
	c.k.mu.Unlock()

	if !asked {
		page, err := c.ask(ctx, mpt.IOUnit8)
		if err != nil {
			return nil, nil, err
		}

		limits = []poll.TemperatureLimit{}
		for _, l := range mpt.Limits(page) {
			limits = append(limits, poll.TemperatureLimit{Sensor: l.Sensor, Number: l.Number, Celsius: l.Celsius})
		}

		c.k.mu.Lock()
		c.k.cardLimits[c.hba] = limits
		c.k.mu.Unlock()
	}

	page, err := c.ask(ctx, mpt.IOUnit9)
	if err != nil {
		return nil, limits, err
	}

	var readings []poll.SensorReading
	for _, r := range mpt.Readings(page) {
		readings = append(readings, poll.SensorReading{Sensor: r.Sensor, Celsius: r.Celsius})
	}

	return readings, limits, nil
}

// mostDevices is how many devices a card is asked about before it is taken to be listing the same ones round again.
const mostDevices = 4096

// refused is how many disks and enclosure processors a card has found, and those it keeps from the kernel and why: a disk that failed to start, a
// route that cannot be reached, a device it has blocked. A device it keeps is never in /sys, so only the card can say. The card is asked about each
// device it has found in turn, and about its expanders first, to name the expander each device hangs off.
func (c card) refused(ctx context.Context, expanders map[string]string) (*int, []poll.RefusedDevice, error) {
	parents := map[uint16]string{}
	handle := uint16(0xffff)
	for range mostExpanders {
		page, err := c.ask(ctx, mpt.NextExpanderPage(handle))
		if err != nil {
			return nil, nil, err
		}

		e, ok := mpt.ExpanderOf(page)
		if !ok || e.Handle == handle {
			break
		}
		handle = e.Handle
		parents[e.Handle] = expanders[e.Address]
	}

	found := 0
	var refused []poll.RefusedDevice
	handle = 0xffff
	for range mostDevices {
		page, err := c.ask(ctx, mpt.NextDevicePage(handle))
		if err != nil {
			return nil, nil, err
		}

		// a card with no device after the last has no such page
		d, ok := mpt.DeviceOf(page)
		if !ok || d.Handle == handle {
			break
		}
		handle = d.Handle

		if !d.End() {
			continue
		}
		found++

		if reason := d.Refused(); reason != "" {
			refused = append(refused, poll.RefusedDevice{SASAddress: d.Address, Expander: parents[d.Parent], Phy: d.Phy, Reason: reason})
		}
	}

	return &found, refused, nil
}

// slotMarks is what an enclosure says of each of its slots beyond its status and its lights, each slot numbered as the kernel numbers it: the
// kernel names a slot for what the enclosure calls it, or for its place among the slots when it calls it nothing, and keeps its number beside it.
func (k *Kernel) slotMarks(dir string, enclosure *ses.Enclosure) []poll.SlotMarks {
	numbers := map[string]string{}
	if names, err := os.ReadDir(filepath.Join(dir, enclosureDir)); err == nil && len(names) > 0 {
		slots, _ := os.ReadDir(filepath.Join(dir, enclosureDir, names[0].Name()))
		for _, slot := range slots {
			a := attrs{k: k, dir: filepath.Join(dir, enclosureDir, names[0].Name(), slot.Name())}
			if given := a.optional("slot"); given != "" || slot.IsDir() {
				numbers[slot.Name()] = slotNumber(given, slot.Name())
			}
		}
	}

	var out []poll.SlotMarks
	place := 0
	for i := range enclosure.Elements {
		e := &enclosure.Elements[i]
		if !e.Kind.Slot() {
			continue
		}

		named := e.Name
		if _, known := numbers[named]; named == "" || !known {
			named = strconv.Itoa(place)
		}
		number, known := numbers[named]
		if !known {
			number = named
		}
		place++

		marks := poll.SlotMarks{Slot: number}
		for _, m := range e.Marks() {
			marks.Marks = append(marks.Marks, poll.Problem{Name: m.Name, Set: m.Set})
		}

		out = append(out, marks)
	}

	return out
}

// otherPages asks an enclosure for the pages beside those that describe what it holds: the list of what it has, then each of the others it lists.
// Not every enclosure has each, and going without costs only that page: nothing here fails.
func (k *Kernel) otherPages(ctx context.Context, device string, out *poll.EnclosureSensors) {
	if k.skip.Has(skip.EnclosurePages) {
		return
	}

	sent, err := k.devices.Diagnostic(ctx, device, ses.PageSupported)
	if err != nil {
		return
	}
	listed, err := ses.Supported(sent)
	if err != nil {
		return
	}

	for _, page := range listed {
		out.Pages = append(out.Pages, int(page))
	}

	words := func(texts []ses.Text) []poll.Words {
		w := make([]poll.Words, 0, len(texts))
		for _, t := range texts {
			w = append(w, poll.Words{Subenclosure: t.Subenclosure, Text: t.Text})
		}

		return w
	}

	for _, page := range []byte{ses.PageHelp, ses.PageString, ses.PageNickname, ses.PageFirmware} {
		if !slices.Contains(listed, page) {
			continue
		}

		sent, err := k.devices.Diagnostic(ctx, device, page)
		if err != nil {
			continue
		}

		switch page {
		case ses.PageHelp, ses.PageString:
			texts, _ := ses.Texts(page, sent)
			if page == ses.PageHelp {
				out.Help = words(texts)
			} else {
				out.Strings = words(texts)
			}
		case ses.PageNickname:
			names, _ := ses.Nicknames(sent)
			out.Nicknames = words(names)
		case ses.PageFirmware:
			states, _ := ses.FirmwareStates(sent)
			for _, f := range states {
				out.Firmware = append(out.Firmware, poll.Words{Subenclosure: f.Subenclosure, Text: f.Status})
			}
		}
	}
}
