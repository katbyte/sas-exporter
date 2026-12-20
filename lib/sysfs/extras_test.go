package sysfs_test

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/katbyte/go-kt/pointer"
	"github.com/katbyte/sas-exporter/lib/devices"
	"github.com/katbyte/sas-exporter/lib/mpt"
	"github.com/katbyte/sas-exporter/lib/poll"
	"github.com/katbyte/sas-exporter/lib/scsi"
	"github.com/katbyte/sas-exporter/lib/ses"
	"github.com/katbyte/sas-exporter/lib/skip"
	"github.com/katbyte/sas-exporter/lib/smp"
	"github.com/katbyte/sas-exporter/lib/sysfs"
	"github.com/katbyte/sas-exporter/lib/sysfs/sysfstest"
)

// The extras the kernel keeps in /sys are read only when turned on: a card's errors on its link to the machine, a disk's size, speed, blocks and
// caches, and the commands an enclosure's processor has had.
func TestTheExtrasInSys(t *testing.T) {
	t.Parallel()

	tree := sysfstest.New(t)
	node := tree.Card(1)
	node.Phys(0, 3, sysfstest.Rate12)
	backplane := node.Expander(0, 1, 2, 3)
	backplane.Phys(0, 1, sysfstest.Rate12)
	disk := backplane.Disk(0, "sda", "Z0000001")
	shelf := backplane.Enclosure(1)

	tree.Write(node.Slot(), "aer_dev_correctable", "RxErr 2\nBadTLP 0\nTOTAL_ERR_COR 2\n")
	tree.Write(node.Slot(), "aer_dev_fatal", "Undefined 0\nTOTAL_ERR_FATAL 0\n")
	tree.Write(filepath.Join(disk, "block", "sda"), "size", "39063650304")
	tree.Write(filepath.Join(disk, "block", "sda", "queue"), "logical_block_size", "512")
	tree.Write(filepath.Join(disk, "block", "sda", "queue"), "physical_block_size", "4096")
	tree.Write(filepath.Join(disk, "scsi_disk", filepath.Base(disk)), "cache_type", "write back, no read (daft)")
	if err := os.WriteFile(filepath.Join(disk, "vpd_pgb1"), []byte{0, 0xb1, 0, 0x3c, 0x1c, 0x20}, 0o600); err != nil {
		t.Fatal(err)
	}
	tree.Write(filepath.Dir(filepath.Dir(shelf.Dir)), "ioerr_cnt", "0x3")

	k := sysfs.New(tree.Root, sysfs.Devices{}).Skipping(skip.Everything())

	hbas, err := k.HBAs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []poll.PCIeError{{Severity: "correctable", Name: "RxErr", Count: 2}, {Severity: "correctable", Name: "BadTLP"}, {Severity: "fatal", Name: "Undefined"}}
	if !reflect.DeepEqual(hbas[0].PCIeErrors, want) {
		t.Errorf("the card's errors on its link = %+v, want %+v and no totals", hbas[0].PCIeErrors, want)
	}

	links, err := k.Links(t.Context(), card)
	if err != nil || len(links.Devices) != 1 {
		t.Fatalf("links = %+v (%v)", links, err)
	}
	d := links.Devices[0]
	if pointer.From(d.Size) != 39063650304*512 || pointer.From(d.RPM) != 7200 || pointer.From(d.LogicalBlock) != 512 || pointer.From(d.PhysicalBlock) != 4096 {
		t.Errorf("the disk holds %v bytes at %v turns a minute in blocks of %v and %v", pointer.From(d.Size), pointer.From(d.RPM), pointer.From(d.LogicalBlock), pointer.From(d.PhysicalBlock))
	}
	if !pointer.From(d.WriteCache) || d.ReadCache == nil || *d.ReadCache {
		t.Errorf("a disk writing back with its read cache off reads as write %v, read %v", d.WriteCache, d.ReadCache)
	}

	enclosures, err := k.Enclosures(t.Context(), card)
	if err != nil || len(enclosures) != 1 || enclosures[0].Commands == nil {
		t.Fatalf("enclosures = %+v (%v)", enclosures, err)
	}
	if c := enclosures[0].Commands; pointer.From(c.Errors) != 3 || pointer.From(c.Sent) != 0 {
		t.Errorf("the enclosure's processor's commands = %+v, want three errors", c)
	}

	// none of it is read unless turned on
	plain := sysfs.New(tree.Root, sysfs.Devices{})
	hbas, _ = plain.HBAs(t.Context())
	links, _ = plain.Links(t.Context(), card)
	enclosures, _ = plain.Enclosures(t.Context(), card)
	if hbas[0].PCIeErrors != nil || links.Devices[0].Size != nil || links.Devices[0].RPM != nil || enclosures[0].Commands != nil {
		t.Error("an extra was read without being turned on")
	}
}

// A solid state disk has no platters, and turns at 0 rather than being left out.
func TestASolidStateDiskTurnsAtNothing(t *testing.T) {
	t.Parallel()

	tree := sysfstest.New(t)
	node := tree.Card(1)
	node.Phys(0, 0, sysfstest.Rate12)
	disk := node.Disk(0, "sda", "Z0000001")
	if err := os.WriteFile(filepath.Join(disk, "vpd_pgb1"), []byte{0, 0xb1, 0, 0x3c, 0, 1}, 0o600); err != nil {
		t.Fatal(err)
	}

	links, err := sysfs.New(tree.Root, sysfs.Devices{}).Skipping(skip.Everything()).Links(t.Context(), card)
	if err != nil || links.Devices[0].RPM == nil || *links.Devices[0].RPM != 0 {
		t.Errorf("a solid state disk turns at %v (%v), want 0", links.Devices[0].RPM, err)
	}
}

// pages stands in for the disks' answers to questions beyond how they are: by the command and the page it asks for. A command with no answer is
// one the disk has no such page for. It counts what it was asked.
type pages struct {
	answers map[string][]byte
	asked   map[string]int
}

func (p *pages) command(_ context.Context, _ string, command []byte, _ int) ([]byte, error) {
	key := string(command[:3])
	p.asked[key]++
	if sent, known := p.answers[key]; known {
		return sent, nil
	}

	return nil, &devices.RefusalError{Status: 0x02, Sense: answer(0x5, 0x24, 0x00)}
}

// key is how pages knows a question: its first three bytes.
func key(command []byte, _ int) string {
	return string(command[:3])
}

// log is a disk's page of logs with those parameters, each four bytes long.
func log(page byte, params map[uint16]uint32) []byte {
	sent := []byte{page, 0, 0, 0}
	for code := range uint16(16) {
		if value, set := params[code]; set {
			sent = binary.BigEndian.AppendUint16(sent, code)
			sent = append(sent, 0x03, 4)
			sent = binary.BigEndian.AppendUint32(sent, value)
		}
	}
	binary.BigEndian.PutUint16(sent[2:], uint16(len(sent)-4)) //nolint:gosec // G115: a test page is short

	return sent
}

// Each page of what a disk says of itself is asked for when it is turned on, and read into what the disk says; a page a disk does not have is
// asked for once and not again.
func TestWhatADiskSaysOfItself(t *testing.T) {
	t.Parallel()

	tree, _, names := shelfOfDisks(t)
	underway := answer(0x2, 0x04, 0x09)
	underway[15], underway[16] = 0x80, 0x80

	vpd := make([]byte, 18)
	vpd[1], vpd[5] = 0x8a, 0x01
	binary.BigEndian.PutUint16(vpd[12:], 100)
	mode := make([]byte, 8+40)
	mode[8], mode[9], mode[11] = 0x1a, 38, 0x02
	binary.BigEndian.PutUint32(mode[12:], 300)
	phy := make([]byte, 48)
	phy[3] = 44
	binary.BigEndian.PutUint32(phy[32:], 6)
	ports := append([]byte{0x18, 0, 0, 0, 0, 1, 0x03, 52, 0x06, 0, 1, 1}, phy...)
	binary.BigEndian.PutUint16(ports[2:], uint16(len(ports)-4)) //nolint:gosec // G115: a test page is short

	p := &pages{asked: map[string]int{}, answers: map[string][]byte{
		key(scsi.VPD(scsi.VPDPower)):         vpd,
		key(scsi.Mode(scsi.ModePower)):       mode,
		key(scsi.Log(scsi.LogTransitions)):   log(scsi.LogTransitions, map[uint16]uint32{1: 40, 2: 39}),
		key(scsi.Log(scsi.LogCycles)):        log(scsi.LogCycles, map[uint16]uint32{3: 50000, 4: 12}),
		key(scsi.Log(scsi.LogReadErrors)):    log(scsi.LogReadErrors, map[uint16]uint32{6: 1}),
		key(scsi.Log(scsi.LogInformational)): {0x2f, 0, 0, 8, 0, 0, 0x03, 4, 0, 0, 30, 0},
		key(scsi.Defects()):                  {0, 0x0c, 0, 16},
		key(scsi.Log(scsi.LogPorts)):         ports,
	}}
	d := &disks{answers: map[string][][]byte{names[0]: {underway}, names[1]: {awake}, names[2]: {awake}}}
	asking := d.devices()
	asking.Command = p.command

	k := sysfs.New(tree.Root, asking).Skipping(skip.Everything())
	got, err := k.Sensors(t.Context(), card)
	if err != nil || got.Unread != nil || got.Unavailable != "" {
		t.Fatalf("sensors: %v, with %v unread and %q unavailable", err, got.Unread, got.Unavailable)
	}
	if len(got.Disks) != 3 || len(got.Power) != 3 {
		t.Fatalf("%d disks said more of themselves and %d their power state, want three of each", len(got.Disks), len(got.Power))
	}

	first := got.Disks[0]
	if first.Disk != "sda" || first.Operation != "self_test" || first.Done != 0.5 {
		t.Errorf("the first disk is %s, %s %v done, want sda half through a self-test", first.Disk, first.Operation, first.Done)
	}
	if len(first.Conditions) != 6 || first.Conditions[0].State != "idle" || !*first.Conditions[0].Supported || !*first.Conditions[0].Enabled || *first.Conditions[0].Timer != 30 || *first.Conditions[0].Recovery != 0.1 {
		t.Errorf("the first disk's power settings = %+v", first.Conditions)
	}
	if !reflect.DeepEqual(first.Transitions, []poll.Count{{Name: "active", Value: 40}, {Name: "idle", Value: 39}}) {
		t.Errorf("transitions = %+v", first.Transitions)
	}
	if first.Cycles == nil || pointer.From(first.Cycles.StartStop) != 12 || pointer.From(first.Cycles.StartStopLimit) != 50000 {
		t.Errorf("cycles = %+v", first.Cycles)
	}
	if !reflect.DeepEqual(first.Errors, []poll.DiskError{{Operation: "read", Name: "uncorrected", Value: 1}}) || pointer.From(first.Defects) != 2 || first.Failing == nil || *first.Failing {
		t.Errorf("errors = %+v, %v bad blocks, failing %v", first.Errors, first.Defects, first.Failing)
	}
	if first.Wear != nil {
		t.Errorf("a disk with no page of wear is worn %v", *first.Wear)
	}
	if !reflect.DeepEqual(first.Links, []poll.DiskLink{{Port: 1, Phy: 0, Errors: poll.PhyErrors{InvalidDwords: 6}}}) {
		t.Errorf("links = %+v", first.Links)
	}

	// a page none of the disks has is asked of each once, and of none again
	wear := key(scsi.Log(scsi.LogWear))
	if _, err := k.Sensors(t.Context(), card); err != nil {
		t.Fatal(err)
	}
	if p.asked[wear] != 3 || p.asked[key(scsi.Log(scsi.LogCycles))] != 6 {
		t.Errorf("over two rounds the page of wear was asked %d times and of cycles %d, want 3 and 6", p.asked[wear], p.asked[key(scsi.Log(scsi.LogCycles))])
	}

	// with no extras turned on, a disk is asked only how it is
	asked := len(p.asked)
	clear(p.asked)
	if _, err := sysfs.New(tree.Root, asking).Sensors(t.Context(), card); err != nil || len(p.asked) != 0 {
		t.Errorf("with no extras turned on, %d of %d questions were asked (%v)", len(p.asked), asked, err)
	}
}

// A disk that takes seconds to fail a question is the last asked that round, and is not asked again.
func TestADiskSlowToFailAPage(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tree, _, names := shelfOfDisks(t)
		d := &disks{answers: map[string][][]byte{names[0]: {awake}, names[1]: {awake}, names[2]: {awake}}}
		asking := d.devices()
		var asked []string
		// the first disk hangs, and the others have no such page
		asking.Command = func(_ context.Context, device string, _ []byte, _ int) ([]byte, error) {
			asked = append(asked, device)
			if device != names[0] {
				return nil, &devices.RefusalError{Status: 0x02, Sense: answer(0x5, 0x24, 0x00)}
			}
			time.Sleep(10 * time.Second)

			return nil, errors.New("the disk did not answer")
		}

		k := sysfs.New(tree.Root, asking).Skipping(skip.Set{skip.DeviceCycles: false})
		got, err := k.Sensors(t.Context(), card)
		if err != nil || got.Unread == nil || !strings.Contains(got.Unread.Error(), "not asked again") || len(asked) != 1 {
			t.Fatalf("with a disk that hangs: %v, %v unread, %d asked; want it said, and nothing asked after it", err, got.Unread, len(asked))
		}

		if _, err := k.Sensors(t.Context(), card); err != nil || len(asked) != 3 || asked[1] == asked[0] || asked[2] == asked[0] {
			t.Errorf("the next round asked %v, want the other two disks and not the one that hung", asked)
		}
	})
}

// expanders stands in for the expanders: each phy's events, a phy with nothing set up to count, the faults it has recorded and its notices.
type expanders struct {
	asked map[string]int
	slow  bool
}

func (x *expanders) smp(_ context.Context, expander string, question []byte) ([]byte, error) {
	x.asked[expander+" "+string(question)]++
	if x.slow {
		time.Sleep(10 * time.Second)

		return nil, errors.New("the card gave up on the expander")
	}

	switch question[1] {
	case 0x14:
		// the second phy has nothing set up to count, as each of data's has: four places for events, none filled
		if question[9] == 1 {
			return append([]byte{0x41, 0x14, 0, 0x0f, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 3, 4}, make([]byte, 48)...), nil
		}

		sent := []byte{0x41, 0x14, 0, 0, 0, 0, 0, 0, 0, question[9], 0, 0, 0, 0, 3, 1, 0, 0, 0, 0x01, 0, 0, 0, 7, 0, 0, 0, 0}

		return sent, nil
	case 0x03:
		return append([]byte{0x41, 0x03, 0, 0, 0, 0, 0, 1, 0, 1, 0, 1, 4, 0, 0, 0, 0, 0, 0, 1}, 0x21, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0), nil
	case 0x06:
		// data's expanders keep one kind of notice, and say the rest are an invalid field
		if question[4] != smp.BroadcastChange {
			return []byte{0x41, 0x06, 0x2a, 0}, nil
		}

		return []byte{0x41, 0x06, 0, 0, 0, 0, 0, 0, 0, 0, 2, 1, 0, 0xff, 0, 0, 0, 5, 0, 0}, nil
	}

	return nil, errors.New("no such question")
}

// Each expander is asked what it counts on each phy, the faults it has recorded and the notices it has sent. A phy with nothing set up to count,
// and a kind of notice it does not keep, are asked about once and not again.
func TestWhatAnExpanderSaysOfItself(t *testing.T) {
	t.Parallel()

	tree, _, h := machine(t)
	x := &expanders{asked: map[string]int{}}
	asking := h.devices()
	asking.SMP = x.smp

	k := sysfs.New(tree.Root, asking).Skipping(skip.Set{skip.ExpanderPhyEvents: false, skip.ExpanderSelfConfig: false, skip.ExpanderBroadcasts: false})
	got, err := k.Sensors(t.Context(), card)
	if err != nil || got.Unread != nil {
		t.Fatalf("sensors: %v, %v unread", err, got.Unread)
	}

	if want := []poll.PhyEvent{{Expander: "expander-1:0", Phy: 0, Name: "invalid_dword", Kind: smp.Counted, Value: 7}}; !reflect.DeepEqual(got.PhyEvents, want) {
		t.Errorf("phy events = %+v, want %+v", got.PhyEvents, want)
	}
	if want := []poll.SelfConfig{{Expander: "expander-1:0", Recorded: 1, Latest: "lost_dword_sync"}}; !reflect.DeepEqual(got.SelfConfig, want) {
		t.Errorf("faults = %+v, want %+v", got.SelfConfig, want)
	}
	if want := []poll.Broadcast{{Expander: "expander-1:0", Kind: "change", Phy: -1, Count: 5}}; !reflect.DeepEqual(got.Broadcasts, want) {
		t.Errorf("notices = %+v, want %+v", got.Broadcasts, want)
	}

	if _, err := k.Sensors(t.Context(), card); err != nil {
		t.Fatal(err)
	}
	if empty, full := x.asked["expander-1:0 "+string(smp.PhyEvents(1))], x.asked["expander-1:0 "+string(smp.PhyEvents(0))]; empty != 1 || full != 2 {
		t.Errorf("over two rounds the empty phy was asked %d times and the other %d, want 1 and 2", empty, full)
	}
	if kept, other := x.asked["expander-1:0 "+string(smp.Broadcasts(smp.BroadcastChange))], x.asked["expander-1:0 "+string(smp.Broadcasts(smp.BroadcastSES))]; kept != 2 || other != 1 {
		t.Errorf("over two rounds the kind of notice it keeps was asked about %d times and one it does not %d, want 2 and 1", kept, other)
	}

	// nothing is asked of an expander unless turned on
	clear(x.asked)
	if _, err := sysfs.New(tree.Root, asking).Sensors(t.Context(), card); err != nil || len(x.asked) != 0 {
		t.Errorf("with no extras turned on, %v was asked (%v)", x.asked, err)
	}
}

// An expander that takes seconds to fail is the last asked that round and is not asked again, as the card's driver resets the card over one.
func TestAnExpanderSlowToFail(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tree, _, h := machine(t)
		x := &expanders{asked: map[string]int{}, slow: true}
		asking := h.devices()
		asking.SMP = x.smp

		k := sysfs.New(tree.Root, asking).Skipping(skip.Everything())
		got, err := k.Sensors(t.Context(), card)
		if err != nil || got.Unread == nil || !strings.Contains(got.Unread.Error(), "not asked again") || len(x.asked) != 1 {
			t.Fatalf("with an expander that hangs: %v, %v unread, %v asked; want it said, and nothing asked after it", err, got.Unread, x.asked)
		}

		if _, err := k.Sensors(t.Context(), card); err != nil || len(x.asked) != 1 {
			t.Errorf("the next round asked %v, want nothing more of the expander", x.asked)
		}
	})
}

// An enclosure's slots are read for what the kernel does not pass on, under the kernel's numbers for them, and its other pages for what it says
// in words, each only when it lists that page.
func TestWhatAnEnclosureSaysOfItsSlotsAndItself(t *testing.T) {
	t.Parallel()

	tree, shelf, h := machine(t)
	h.shelves[shelf.Device].Groups[0].Things[0].Status = [4]byte{0x41, 0x20, 0x40, 0}
	asking := h.devices()
	diagnostic := asking.Diagnostic
	asking.Diagnostic = func(ctx context.Context, device string, page byte) ([]byte, error) {
		switch page {
		case ses.PageSupported:
			return []byte{0x00, 0, 0, 6, 0x00, 0x01, 0x02, 0x03, 0x07, 0x0f}, nil
		case ses.PageHelp:
			return []byte{0x03, 0, 0, 10, 0, 0, 0, 0, 0, 0, 0, 2, 'o', 'k'}, nil
		case ses.PageNickname:
			nickname := make([]byte, 48)
			nickname[0], nickname[3] = 0x0f, 44
			copy(nickname[16:], "front")

			return nickname, nil
		case ses.PageString, ses.PageFirmware:
			t.Errorf("page %#02x was asked for, though the enclosure does not list it", page)
		}

		return diagnostic(ctx, device, page)
	}

	got, err := sysfs.New(tree.Root, asking).Skipping(skip.Everything()).Sensors(t.Context(), card)
	if err != nil || got.Unread != nil || len(got.Enclosures) != 1 {
		t.Fatalf("sensors: %v, %v unread, %d enclosures", err, got.Unread, len(got.Enclosures))
	}

	e := got.Enclosures[0]
	if len(e.Marks) != 1 || e.Marks[0].Slot != "0" {
		t.Fatalf("slot marks = %+v, want slot 0's", e.Marks)
	}
	set := map[string]bool{}
	for _, m := range e.Marks[0].Marks {
		set[m.Name] = m.Set
	}
	if !set["predicted_failure"] || !set["hot_spare"] || !set["do_not_remove"] || set["rebuilding"] {
		t.Errorf("slot 0's marks = %v, want it expected to fail, a spare and not to be pulled", set)
	}

	if !reflect.DeepEqual(e.Pages, []int{0, 1, 2, 3, 7, 15}) || !reflect.DeepEqual(e.Help, []poll.Words{{Text: "ok"}}) || !reflect.DeepEqual(e.Nicknames, []poll.Words{{Text: "front"}}) {
		t.Errorf("pages %v, help %+v, nicknames %+v", e.Pages, e.Help, e.Nicknames)
	}

	// none of it is asked for unless turned on
	if plain, err := sysfs.New(tree.Root, asking).Sensors(t.Context(), card); err != nil || plain.Enclosures[0].Marks != nil || plain.Enclosures[0].Pages != nil {
		t.Errorf("without the extras turned on the enclosure gave marks %v and pages %v", plain.Enclosures[0].Marks, plain.Enclosures[0].Pages)
	}
}

// A card's other sensors are read each round, and the temperatures it warns at once.
func TestACardsOtherSensors(t *testing.T) {
	t.Parallel()

	tree, _, h := machine(t)
	limits := make([]byte, 0x10+0x18)
	limits[0x0c] = 1
	binary.LittleEndian.PutUint16(limits[0x10:], 0x01)
	binary.LittleEndian.PutUint16(limits[0x14:], 90)
	readings := make([]byte, 0x10+0x10)
	readings[0x0c], readings[0x14] = 1, 0x01
	binary.LittleEndian.PutUint16(readings[0x10:], 44)
	h.pages = map[uint32]map[mpt.Page][]byte{0: {mpt.IOUnit8: limits, mpt.IOUnit9: readings}}

	k := sysfs.New(tree.Root, h.devices()).Skipping(skip.Set{skip.CardTemperatureLimits: false})
	for range 2 {
		got, err := k.Sensors(t.Context(), card)
		if err != nil || got.Unread != nil {
			t.Fatalf("sensors: %v, %v unread", err, got.Unread)
		}
		if !reflect.DeepEqual(got.CardLimits, []poll.TemperatureLimit{{Celsius: 90}}) || !reflect.DeepEqual(got.CardReadings, []poll.SensorReading{{Celsius: 44}}) {
			t.Errorf("limits %+v and readings %+v", got.CardLimits, got.CardReadings)
		}
	}
	if h.cardAsks[mpt.IOUnit8] != 1 || h.cardAsks[mpt.IOUnit9] != 2 {
		t.Errorf("over two rounds the limits were asked %d times and the readings %d, want once and twice", h.cardAsks[mpt.IOUnit8], h.cardAsks[mpt.IOUnit9])
	}
}

// cardDevicePage is a card's page about a device it has found: its address, its handle and its parent's, the phy above it, why it is refused,
// its flags and what it is.
func cardDevicePage(address uint64, handle, parent uint16, phy, access byte, flags uint16, info uint32) []byte {
	page := make([]byte, 0x30)
	binary.LittleEndian.PutUint64(page[0x0c:], address)
	binary.LittleEndian.PutUint16(page[0x14:], parent)
	page[0x16], page[0x17] = phy, access
	binary.LittleEndian.PutUint16(page[0x18:], handle)
	binary.LittleEndian.PutUint32(page[0x1c:], info)
	binary.LittleEndian.PutUint16(page[0x20:], flags)

	return page
}

// The card is asked about each device it has found: how many disks and enclosure processors it has, and which it keeps from the kernel, where and
// why. An expander is not counted, and nothing is asked unless turned on.
func TestTheDevicesACardRefuses(t *testing.T) {
	t.Parallel()

	tree := sysfstest.New(t)
	node := tree.Card(1)
	node.Phys(0, 3, sysfstest.Rate12)
	backplane := node.Expander(0, 1, 2, 3)
	backplane.Phys(0, 1, sysfstest.Rate12)
	backplane.Disk(0, "sda", "Z0000001")

	h := &hardware{cards: map[uint32][]byte{0: temperatures(53, 41)}, pages: map[uint32]map[mpt.Page][]byte{0: {
		mpt.NextExpanderPage(0xffff): expanderPage(backplane.Address(), 9, 2, 0),
		mpt.NextDevicePage(0xffff):   cardDevicePage(0x5000cca000000001, 10, 9, 0, 0, 0x0001, 0x0401),
		mpt.NextDevicePage(10):       cardDevicePage(0x5000c50000000002, 11, 9, 1, 0x13, 0x0001, 0x0081),
		mpt.NextDevicePage(11):       cardDevicePage(0x5003048000000003, 12, 1, 0, 0, 0x0001, 0x0002),
	}}}

	got, err := sysfs.New(tree.Root, h.devices()).Skipping(skip.Set{skip.CardRefusedDevices: false}).Sensors(t.Context(), card)
	if err != nil || got.Unread != nil {
		t.Fatalf("sensors: %v, %v unread", err, got.Unread)
	}
	if got.CardDevices == nil || *got.CardDevices != 2 {
		t.Errorf("the card has found %v devices, want 2: the expander is not one", got.CardDevices)
	}
	if want := []poll.RefusedDevice{{SASAddress: "5000c50000000002", Expander: "expander-1:0", Phy: 1, Reason: "sata_start_identification"}}; !reflect.DeepEqual(got.Refused, want) {
		t.Errorf("refused = %+v, want %+v", got.Refused, want)
	}

	clear(h.cardAsks)
	if plain, err := sysfs.New(tree.Root, h.devices()).Sensors(t.Context(), card); err != nil || plain.CardDevices != nil || h.cardAsks[mpt.NextDevicePage(0xffff)] != 0 {
		t.Errorf("with it not turned on the card was asked about its devices %d times (%v)", h.cardAsks[mpt.NextDevicePage(0xffff)], err)
	}
}

// A SATA disk is listed as one, and a SAS disk as one.
func TestASATADiskIsSaidToBeOne(t *testing.T) {
	t.Parallel()

	tree, dirs, _ := shelfOfDisks(t)
	tree.SATA(dirs[1])

	got, err := sysfs.New(tree.Root, sysfs.Devices{}).Links(t.Context(), card)
	if err != nil {
		t.Fatal(err)
	}
	protocols := map[string]string{}
	for _, d := range got.Devices {
		protocols[d.Disk] = d.Protocol
	}
	if want := map[string]string{"sda": "sas", "sdb": "sata", "sdc": "sas"}; !reflect.DeepEqual(protocols, want) {
		t.Errorf("protocols = %v, want %v", protocols, want)
	}
}
