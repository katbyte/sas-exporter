package scsi_test

import (
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	"github.com/katbyte/sas-exporter/lib/scsi"
)

// logPage lays out a log page from its parameters, each a number and its value.
func logPage(page byte, params ...scsi.Parameter) []byte {
	sent := []byte{page, 0, 0, 0}
	for _, p := range params {
		sent = binary.BigEndian.AppendUint16(sent, p.Code)
		sent = append(sent, 0x03, byte(len(p.Value))) //nolint:gosec // G115: a test parameter is short
		sent = append(sent, p.Value...)
	}
	binary.BigEndian.PutUint16(sent[2:], uint16(len(sent)-4)) //nolint:gosec // G115: a test page is short

	return sent
}

func be32(n uint32) []byte {
	return binary.BigEndian.AppendUint32(nil, n)
}

// Every question is one that only reads, says how much room it leaves, and asks for what it is meant to.
func TestTheQuestions(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		ask  func() ([]byte, int)
		want []byte
	}{
		"power states":      {func() ([]byte, int) { return scsi.VPD(scsi.VPDPower) }, []byte{0x12, 0x01, 0x8a, 0, 252, 0}},
		"power settings":    {func() ([]byte, int) { return scsi.Mode(scsi.ModePower) }, []byte{0x5a, 0x08, 0x1a, 0, 0, 0, 0, 0, 252, 0}},
		"power transitions": {func() ([]byte, int) { return scsi.Log(scsi.LogTransitions) }, []byte{0x4d, 0, 0x5a, 0, 0, 0, 0, 0x0f, 0xfc, 0}},
		"bad blocks":        {scsi.Defects, []byte{0x37, 0, 0x0c, 0, 0, 0, 0, 0, 4, 0}},
	} {
		command, room := c.ask()
		if !reflect.DeepEqual(command, c.want) || room == 0 {
			t.Errorf("%s is asked as % x with room for %d, want % x", name, command, room, c.want)
		}
	}
}

// A log page is read into its parameters, a page cut off keeps those before the cut, and a page other than the one asked for is refused.
func TestALogPage(t *testing.T) {
	t.Parallel()

	sent := logPage(scsi.LogCycles, scsi.Parameter{Code: 3, Value: be32(50000)}, scsi.Parameter{Code: 4, Value: be32(42)})
	params, err := scsi.Parameters(scsi.LogCycles, sent)
	if err != nil || len(params) != 2 || params[1].Code != 4 {
		t.Fatalf("the page reads as %v (%v)", params, err)
	}
	if n, ok := params[1].Count(); !ok || n != 42 {
		t.Errorf("the second count = %d (%t), want 42", n, ok)
	}

	if cut, err := scsi.Parameters(scsi.LogCycles, sent[:len(sent)-2]); err != nil || len(cut) != 1 {
		t.Errorf("a page cut short reads as %v (%v), want the parameter before the cut", cut, err)
	}
	if _, err := scsi.Parameters(scsi.LogWear, sent); err == nil {
		t.Error("a page other than the one asked for was read")
	}
	if _, err := scsi.Parameters(scsi.LogWear, []byte{0x11}); !errors.Is(err, scsi.ErrShort) {
		t.Errorf("a page of one byte = %v, want it cut off", err)
	}
	if _, ok := (scsi.Parameter{Value: make([]byte, 9)}).Count(); ok {
		t.Error("nine bytes were read as a count")
	}
}

// Each page of counts is read for what it counts.
func TestWhatADiskCounts(t *testing.T) {
	t.Parallel()

	transitions := scsi.Transitions([]scsi.Parameter{{Code: 1, Value: be32(7)}, {Code: 4, Value: be32(3)}, {Code: 9, Value: be32(1)}, {Code: 5, Value: be32(99)}})
	if want := []scsi.Count{{Name: "active", Value: 7}, {Name: "idle_c", Value: 3}, {Name: "standby_y", Value: 1}}; !reflect.DeepEqual(transitions, want) {
		t.Errorf("transitions read as %v, want %v", transitions, want)
	}

	errs := scsi.Errors([]scsi.Parameter{{Code: 0, Value: []byte{0, 0, 0, 5}}, {Code: 5, Value: make([]byte, 8)}, {Code: 6, Value: []byte{2}}, {Code: 0x8000, Value: []byte{1}}})
	if want := []scsi.Count{{Name: "corrected_at_once", Value: 5}, {Name: "bytes", Value: 0}, {Name: "uncorrected", Value: 2}}; !reflect.DeepEqual(errs, want) {
		t.Errorf("errors read as %v, want %v, and the maker's own left out", errs, want)
	}
	if other := scsi.OtherErrors([]scsi.Parameter{{Code: 0, Value: []byte{0, 9}}}); len(other) != 1 || other[0].Value != 9 {
		t.Errorf("other errors read as %v", other)
	}

	cycles := scsi.ReadCycles([]scsi.Parameter{{Code: 1, Value: []byte("202401")}, {Code: 3, Value: be32(50000)}, {Code: 4, Value: be32(42)}, {Code: 6, Value: be32(300)}})
	if cycles.StartStopLimit == nil || *cycles.StartStopLimit != 50000 || cycles.StartStop == nil || *cycles.StartStop != 42 || cycles.LoadUnload == nil || *cycles.LoadUnload != 300 || cycles.LoadUnloadLimit != nil {
		t.Errorf("cycles read as %+v", cycles)
	}

	if wear, ok := scsi.Wear([]scsi.Parameter{{Code: 1, Value: []byte{0, 0, 0, 12}}}); !ok || wear != 0.12 {
		t.Errorf("wear = %v (%t), want 0.12", wear, ok)
	}
	if _, ok := scsi.Wear(nil); ok {
		t.Error("a disk that says nothing of wear has some")
	}

	if failing, ok := scsi.Failing([]scsi.Parameter{{Code: 0, Value: []byte{0x5d, 0x10, 38}}}); !failing || !ok {
		t.Error("a disk giving a reason to expect failure was read as not")
	}
	if failing, ok := scsi.Failing([]scsi.Parameter{{Code: 0, Value: []byte{0, 0, 38}}}); failing || !ok {
		t.Error("a disk giving no reason to expect failure was read as failing")
	}
}

// A SAS disk's page of its ports gives each phy's four error counts; a port that speaks something else is left out, and so is a phy the page
// is cut off in.
func TestADisksPorts(t *testing.T) {
	t.Parallel()

	phy := func(number byte, counts ...uint32) []byte {
		d := make([]byte, 48)
		d[1], d[3] = number, 44
		for i, n := range counts {
			binary.BigEndian.PutUint32(d[32+4*i:], n)
		}

		return d
	}

	sas := append([]byte{0x06, 0, 1, 2}, append(phy(0, 1, 2, 3, 4), phy(1, 0, 0, 9, 0)...)...)
	other := append([]byte{0x08, 0, 1, 1}, phy(0, 5, 5, 5, 5)...)
	cut := append([]byte{0x06, 0, 1, 1}, phy(0, 7, 7, 7, 7)[:40]...)

	got := scsi.Ports([]scsi.Parameter{{Code: 1, Value: sas}, {Code: 2, Value: other}, {Code: 3, Value: cut}})
	want := []scsi.PortPhy{{Port: 1, Phy: 0, Counts: [4]uint32{1, 2, 3, 4}}, {Port: 1, Phy: 1, Counts: [4]uint32{0, 0, 9, 0}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the ports read as %+v, want %+v", got, want)
	}
}

// What a disk says of its power states and its timers for them is put together by state.
func TestADisksPowerSettings(t *testing.T) {
	t.Parallel()

	vpd := make([]byte, 18)
	vpd[1], vpd[3] = 0x8a, 14
	vpd[4], vpd[5] = 0x01, 0x03 // standby, idle and idle_b
	binary.BigEndian.PutUint16(vpd[6:], 15000)
	binary.BigEndian.PutUint16(vpd[12:], 50)

	states, err := scsi.PowerStates(vpd)
	if err != nil {
		t.Fatal(err)
	}
	if !*states["idle"].Supported || !*states["idle_b"].Supported || *states["idle_c"].Supported || !*states["standby"].Supported || *states["standby_y"].Supported {
		t.Errorf("the states a disk has read wrongly: %+v", states)
	}
	if *states["stopped"].Recovery != 15 || *states["idle"].Recovery != 0.05 {
		t.Errorf("coming back from stopped takes %v s and from idle %v s, want 15 and 0.05", *states["stopped"].Recovery, *states["idle"].Recovery)
	}

	// the header, no description of blocks, and the page: idle_a on at 20 s, standby_z on at 15 minutes, the rest off
	mode := make([]byte, 8+40)
	mode[8], mode[9] = 0x1a, 38
	mode[11] = 0x03
	binary.BigEndian.PutUint32(mode[12:], 200)
	binary.BigEndian.PutUint32(mode[16:], 9000)
	if err := scsi.PowerTimers(mode, states); err != nil {
		t.Fatal(err)
	}
	if !*states["idle"].Enabled || *states["idle"].Timer != 20 || !*states["standby"].Enabled || *states["standby"].Timer != 900 || *states["idle_c"].Enabled {
		t.Errorf("the timers read wrongly: idle %v/%v, standby %v/%v", *states["idle"].Enabled, *states["idle"].Timer, *states["standby"].Enabled, *states["standby"].Timer)
	}

	// an older disk's page has only the first two timers
	old := map[string]*scsi.Condition{}
	if err := scsi.PowerTimers(append(make([]byte, 8), 0x1a, 0x0a, 0, 0x02, 0, 0, 0, 50, 0, 0, 0, 0), old); err != nil || len(old) != 2 || *old["idle"].Timer != 5 {
		t.Errorf("an older disk's timers read as %v (%v)", old, err)
	}

	if _, err := scsi.PowerStates(vpd[:10]); !errors.Is(err, scsi.ErrShort) {
		t.Errorf("a page of power states cut off = %v", err)
	}
	if err := scsi.PowerTimers(append(make([]byte, 8), 0x08, 0x0a), old); err == nil {
		t.Error("a page of the cache's settings was read as the power settings")
	}
}

// The header of a list of bad blocks says how many there are, by its length and the form each is given in.
func TestBadBlocks(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		sent  []byte
		count uint64
		ok    bool
	}{
		"three by index":            {[]byte{0, 0x0c, 0, 24}, 3, true},
		"two in short form":         {[]byte{0, 0x08, 0, 8}, 2, true},
		"none":                      {[]byte{0, 0x0c, 0, 0}, 0, true},
		"the list it was made with": {[]byte{0, 0x14, 0, 24}, 0, false},
		"in the maker's own form":   {[]byte{0, 0x0e, 0, 24}, 0, false},
		"cut off":                   {[]byte{0, 0x0c}, 0, false},
	} {
		if count, ok := scsi.DefectCount(c.sent); count != c.count || ok != c.ok {
			t.Errorf("%s = %d (%t), want %d (%t)", name, count, ok, c.count, c.ok)
		}
	}
}
