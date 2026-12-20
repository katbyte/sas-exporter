package sysfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/katbyte/sas-exporter/lib/devices"
	"github.com/katbyte/sas-exporter/lib/poll"
	"github.com/katbyte/sas-exporter/lib/scsi"
	"github.com/katbyte/sas-exporter/lib/sense"
	"github.com/katbyte/sas-exporter/lib/skip"
)

// disks gathers what each disk on one card says of itself as its tree is gone through: its power state, and what else of it is asked for.
type disks struct {
	k     *Kernel
	power []poll.DevicePower
	read  []poll.DiskSensors
	// failed is the first few questions that would not be answered and more how many others there were, and quiet says one took so long over it
	// that nothing more is asked this round
	failed []error
	more   int
	quiet  bool
}

// asksDisks says whether anything at all is to be asked of the disks.
func (k *Kernel) asksDisks() bool {
	sensing := k.devices.Sense != nil && (!k.skip.Has(skip.DevicePower) || !k.skip.Has(skip.DeviceProgress))
	paging := k.devices.Command != nil && k.skip.Any(skip.DiskPages)

	return sensing || paging
}

// fail notes a question that was not answered, by name for the first few and by number after.
func (p *disks) fail(err error) {
	if len(p.failed) < most {
		p.failed = append(p.failed, err)

		return
	}

	p.more++
}

// unreadable says a device's own files could not be read. One that went as it was being read is no failure, and any other is noted and does not
// stop the rest being asked.
func (p *disks) unreadable(name string, err error) bool {
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		p.fail(fmt.Errorf("%s: %w", name, err))
	}

	return err != nil
}

// unread is the questions that were not answered, each as an error of its own.
func (p *disks) unread() []error {
	if p.more == 0 {
		return p.failed
	}

	return append(slices.Clone(p.failed), fmt.Errorf("and %d more", p.more))
}

// below asks each SAS disk below one card or expander what is asked for. The first that cannot be asked at all stops the rest being asked, and is
// the error: they are opened the same way and would be refused the same way.
func (p *disks) below(ctx context.Context, n *node) error {
	for i := range n.ports {
		for _, e := range n.ports[i].ends {
			if err := p.disk(ctx, e); err != nil {
				return err
			}
		}

		for j := range n.ports[i].expanders {
			if err := p.below(ctx, &n.ports[i].expanders[j]); err != nil {
				return err
			}
		}
	}

	return nil
}

// asked is one disk being asked: its address, which stays the same, the kernel's name for it, and the device it is asked through.
type asked struct {
	at     string
	name   string
	device string
}

// disk asks the device at the end of one line what is asked for, if it is a SAS disk the kernel has made a device to ask through. A SATA disk is
// spoken to through the card, which may answer for it, so it is not asked.
func (p *disks) disk(ctx context.Context, e end) error {
	if p.quiet {
		return nil
	}

	dir, err := scsiDir(e)
	if p.unreadable(e.name, err) || dir == "" {
		return nil
	}

	a := attrs{k: p.k, dir: dir}
	line := attrs{k: p.k, dir: filepath.Join(e.dir, sasDeviceDir, e.name)}
	kind, speaks, at := a.text("type"), line.optional("target_port_protocols"), line.text("sas_address")
	if p.unreadable(e.name, cmp.Or(a.err, line.err)) {
		return nil
	}
	if !slices.Contains(diskKinds, kind) || (speaks != "" && !strings.Contains(speaks, sasProtocol)) {
		return nil
	}

	generic, err := os.Readlink(filepath.Join(dir, "generic"))
	if err != nil {
		return nil //nolint:nilerr // the kernel has made no device to ask this disk through, so it is left unasked as a SATA one is
	}

	p.k.mu.Lock()
	silent := p.k.silent[at]
	p.k.mu.Unlock()
	if silent {
		return nil
	}

	d := asked{at: at, name: filepath.Base(dir), device: filepath.Base(generic)}
	number, disk := p.k.named(dir)
	report := poll.DiskSensors{Serial: number, Disk: disk}

	if err := p.sense(ctx, d, &report); err != nil {
		return err
	}
	if err := p.pages(ctx, d, &report); err != nil {
		return err
	}

	if report.Operation != "" || report.Conditions != nil || report.Transitions != nil || report.Cycles != nil || report.Errors != nil || report.Defects != nil || report.Failing != nil || report.Wear != nil || report.Links != nil {
		p.read = append(p.read, report)
	}

	return nil
}

// sense asks one disk how it is, which is where it says what power state it is in and how far it is through anything under way. The question is
// one the disk's electronics answer, so a disk that is asleep stays so.
func (p *disks) sense(ctx context.Context, d asked, report *poll.DiskSensors) error {
	power, progress := !p.k.skip.Has(skip.DevicePower), !p.k.skip.Has(skip.DeviceProgress)
	if p.k.devices.Sense == nil || (!power && !progress) {
		return nil
	}

	start := time.Now()
	answer, err := p.answer(ctx, d.device)
	if err != nil {
		return p.went(ctx, d, "how it is", err, time.Since(start))
	}

	if power {
		state, by := answer.Power()
		p.power = append(p.power, poll.DevicePower{Serial: report.Serial, Disk: report.Disk, State: state, By: by})
	}
	if operation, done, ok := answer.Progress(); progress && ok {
		report.Operation, report.Done = operation, done
	}

	return nil
}

// answer asks one disk how it is, through the device of that name. A disk with news it had been waiting to give, a restart say, gives that
// first, and is asked once more.
func (p *disks) answer(ctx context.Context, device string) (sense.Answer, error) {
	var answer sense.Answer
	for range 2 {
		sent, err := p.k.devices.Sense(ctx, device)
		if err != nil {
			return sense.Answer{}, err
		}

		if answer, err = sense.Parse(sent); err != nil || !answer.Again() {
			return answer, err
		}
	}

	return answer, nil
}

// went deals with how asking a disk went: nil for an answer, or for a question the disk did not answer, which is noted and not asked again if it
// took seconds; the error itself for what stops every disk being asked, being kept out or stopped part way.
func (p *disks) went(ctx context.Context, d asked, what string, err error, took time.Duration) error {
	switch {
	case err == nil:
		return nil
	case kept(err) || ctx.Err() != nil:
		return err
	case took >= slow:
		p.quiet = true
		p.k.mu.Lock()
		p.k.silent[d.at] = true
		p.k.mu.Unlock()
		p.fail(fmt.Errorf("%s took %s and failed to say %s, so no more disks were asked this round and it is not asked again: %w", d.name, took.Round(time.Millisecond), what, err))
	default:
		p.fail(fmt.Errorf("%s: %s: %w", d.name, what, err))
	}

	return nil
}

// ask asks one disk for one page, and gives its answer, or nothing when it did not give one. A disk that says it has no such page is not asked for
// it again. The error is only for what stops every disk being asked.
func (p *disks) ask(ctx context.Context, d asked, what string, command []byte, room int) ([]byte, error) {
	key := d.at + "\x00" + string(command)
	p.k.mu.Lock()
	none := p.k.none[key]
	p.k.mu.Unlock()
	if p.quiet || none {
		return nil, nil
	}

	start := time.Now()
	sent, err := p.k.devices.Command(ctx, d.device, command, room)
	took := time.Since(start)

	if errors.Is(err, devices.ErrNoSuch) {
		p.k.mu.Lock()
		p.k.none[key] = true
		p.k.mu.Unlock()

		return nil, nil
	}

	return sent, p.went(ctx, d, what, err, took)
}

// log asks one disk for one page of what it has counted, and reads it into its parameters. Nothing is a disk that did not give it.
func (p *disks) log(ctx context.Context, d asked, what string, page byte) ([]scsi.Parameter, error) {
	command, room := scsi.Log(page)
	sent, err := p.ask(ctx, d, what, command, room)
	if sent == nil || err != nil {
		return nil, err
	}

	params, err := scsi.Parameters(page, sent)
	if err != nil {
		p.fail(fmt.Errorf("%s: %s: %w", d.name, what, err))
	}

	return params, nil
}

// pages asks one disk for each page of what it says of itself that is asked for.
func (p *disks) pages(ctx context.Context, d asked, report *poll.DiskSensors) error {
	if p.k.devices.Command == nil {
		return nil
	}

	for _, part := range []struct {
		part skip.Part
		ask  func(context.Context, asked, *poll.DiskSensors) error
	}{
		{skip.DevicePowerSettings, p.settings},
		{skip.DevicePowerCounts, p.transitions},
		{skip.DeviceCycles, p.cycles},
		{skip.DeviceErrors, p.errors},
		{skip.DeviceWear, p.wear},
		{skip.DeviceLinks, p.links},
	} {
		if p.k.skip.Has(part.part) {
			continue
		}
		if err := part.ask(ctx, d, report); err != nil {
			return err
		}
	}

	return nil
}

// settings asks which power states a disk has, how long each takes to come back from, and which of its timers are on.
func (p *disks) settings(ctx context.Context, d asked, report *poll.DiskSensors) error {
	command, room := scsi.VPD(scsi.VPDPower)
	sent, err := p.ask(ctx, d, "its power states", command, room)
	if err != nil {
		return err
	}

	conditions := map[string]*scsi.Condition{}
	if sent != nil {
		if conditions, err = scsi.PowerStates(sent); err != nil {
			p.fail(fmt.Errorf("%s: %w", d.name, err))
			conditions = map[string]*scsi.Condition{}
		}
	}

	command, room = scsi.Mode(scsi.ModePower)
	if sent, err = p.ask(ctx, d, "its power settings", command, room); err != nil {
		return err
	}
	if sent != nil {
		if err := scsi.PowerTimers(sent, conditions); err != nil {
			p.fail(fmt.Errorf("%s: %w", d.name, err))
		}
	}

	for _, state := range scsi.States {
		if c, said := conditions[state]; said {
			report.Conditions = append(report.Conditions, poll.PowerCondition{State: state, Supported: c.Supported, Enabled: c.Enabled, Timer: c.Timer, Recovery: c.Recovery})
		}
	}

	return nil
}

// transitions asks how many times a disk has gone into each power state.
func (p *disks) transitions(ctx context.Context, d asked, report *poll.DiskSensors) error {
	params, err := p.log(ctx, d, "how often it changed power state", scsi.LogTransitions)
	for _, c := range scsi.Transitions(params) {
		report.Transitions = append(report.Transitions, poll.Count{Name: c.Name, Value: c.Value})
	}

	return err
}

// cycles asks how many times a disk has started and stopped and parked its heads.
func (p *disks) cycles(ctx context.Context, d asked, report *poll.DiskSensors) error {
	params, err := p.log(ctx, d, "how often it started and stopped", scsi.LogCycles)
	if c := scsi.ReadCycles(params); c != (scsi.Cycles{}) {
		report.Cycles = &poll.Cycles{StartStop: c.StartStop, StartStopLimit: c.StartStopLimit, LoadUnload: c.LoadUnload, LoadUnloadLimit: c.LoadUnloadLimit}
	}

	return err
}

// errors asks for a disk's own counts of errors, whether it expects to fail, and how many bad blocks it has found.
func (p *disks) errors(ctx context.Context, d asked, report *poll.DiskSensors) error {
	for _, page := range []struct {
		operation string
		page      byte
	}{{"read", scsi.LogReadErrors}, {"write", scsi.LogWriteErrors}, {"verify", scsi.LogVerifyErrors}, {"other", scsi.LogOtherErrors}} {
		params, err := p.log(ctx, d, "its "+page.operation+" errors", page.page)
		if err != nil {
			return err
		}

		read := scsi.Errors
		if page.page == scsi.LogOtherErrors {
			read = scsi.OtherErrors
		}
		for _, c := range read(params) {
			report.Errors = append(report.Errors, poll.DiskError{Operation: page.operation, Name: c.Name, Value: c.Value})
		}
	}

	params, err := p.log(ctx, d, "whether it expects to fail", scsi.LogInformational)
	if err != nil {
		return err
	}
	if failing, ok := scsi.Failing(params); ok {
		report.Failing = &failing
	}

	command, room := scsi.Defects()
	sent, err := p.ask(ctx, d, "its bad blocks", command, room)
	if count, ok := scsi.DefectCount(sent); ok {
		report.Defects = &count
	}

	return err
}

// wear asks how much of a solid state disk's life is used.
func (p *disks) wear(ctx context.Context, d asked, report *poll.DiskSensors) error {
	params, err := p.log(ctx, d, "how worn it is", scsi.LogWear)
	if wear, ok := scsi.Wear(params); ok {
		report.Wear = &wear
	}

	return err
}

// links asks for the error counts of a disk's own end of each of its links.
func (p *disks) links(ctx context.Context, d asked, report *poll.DiskSensors) error {
	params, err := p.log(ctx, d, "its links' errors", scsi.LogPorts)
	for _, phy := range scsi.Ports(params) {
		c := phy.Counts
		report.Links = append(report.Links, poll.DiskLink{Port: phy.Port, Phy: phy.Phy, Errors: poll.PhyErrors{InvalidDwords: uint64(c[0]), RunningDisparity: uint64(c[1]), LossOfDwordSync: uint64(c[2]), ResetProblems: uint64(c[3])}})
	}

	return err
}
