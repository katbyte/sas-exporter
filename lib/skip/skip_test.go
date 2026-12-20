package skip_test

import (
	"strings"
	"testing"

	"github.com/katbyte/sas-exporter/lib/skip"
)

// A list of parts is read whatever its spacing and case, and leaving out a part leaves out what is within it. Nothing named leaves nothing out.
func TestWhatIsLeftOut(t *testing.T) {
	t.Parallel()

	s, err := skip.Parse(" Phys , slots,,")
	if err != nil {
		t.Fatal(err)
	}
	for part, want := range map[skip.Part]bool{skip.Phys: true, skip.PhyErrors: true, skip.LinkChanges: true, skip.Slots: true, skip.Enclosures: false, skip.EnclosureSensors: false, skip.Devices: false} {
		if s.Has(part) != want {
			t.Errorf("%s left out = %t, want %t", part, s.Has(part), want)
		}
	}
	if s.String() != "phys, slots" {
		t.Errorf("the parts left out read %q, want phys, slots", s.String())
	}

	none, err := skip.Parse("")
	if err != nil || len(none) != 0 || none.Has(skip.Cards) {
		t.Errorf("nothing named = %v (%v), want nothing left out", none, err)
	}
}

// Asking about only some parts leaves out every other, but keeps what is within those named and what they are within: the lanes, for their link
// changes, and the cards' own questions too, as the link changes are asked of the cards.
func TestOnlyThePartsNamed(t *testing.T) {
	t.Parallel()

	s, err := skip.AllBut("link-changes, Slots")
	if err != nil {
		t.Fatal(err)
	}
	if s.String() != "poll, cards, expanders, phy-errors, devices, device-power, enclosure-sensors" {
		t.Errorf("asking about link changes and slots alone leaves out %q", s.String())
	}
	for _, part := range []skip.Part{skip.LinkChanges, skip.Phys, skip.CardSensors, skip.Slots, skip.Enclosures} {
		if s.Has(part) {
			t.Errorf("%s is left out, though it is named or holds one that is", part)
		}
	}

	s, err = skip.AllBut("enclosures")
	if err != nil {
		t.Fatal(err)
	}
	if s.Has(skip.Slots) || s.Has(skip.EnclosureSensors) || !s.Has(skip.Cards) || !s.Has(skip.CardSensors) {
		t.Errorf("asking about the enclosures alone leaves out %q, want everything but them, their slots and their sensors", s.String())
	}

	// what is asked of a card comes only when named, so naming the lanes does not start a hundred questions of each card
	s, err = skip.AllBut("phys")
	if err != nil {
		t.Fatal(err)
	}
	if s.Has(skip.PhyErrors) || !s.Has(skip.LinkChanges) || !s.Has(skip.CardSensors) {
		t.Errorf("asking about the lanes alone leaves out %q, want their errors kept and what is asked of the cards left out", s.String())
	}

	none, err := skip.AllBut("")
	if err != nil || len(none) != 0 {
		t.Errorf("nothing named = %v (%v), want nothing left out", none, err)
	}

	if _, err := skip.AllBut("pools"); err == nil || !strings.Contains(err.Error(), `"pools"`) {
		t.Errorf("asking about pools = %v, want it refused", err)
	}
}

// A name that is no part is refused, with the names there are, so a misspelling cannot leave nothing out unnoticed.
func TestANameThatIsNoPart(t *testing.T) {
	t.Parallel()

	if _, err := skip.Parse("slots,fans"); err == nil || !strings.Contains(err.Error(), `"fans"`) || !strings.Contains(err.Error(), "enclosure-sensors") {
		t.Errorf("a list with fans in it = %v, want it refused, naming fans and the parts there are", err)
	}
}

// An extra is left out until it is turned on, by --extra or by naming it in --metrics, and all turns on every one. Turning on a part that is on
// already is refused, as it would do nothing.
func TestTheExtras(t *testing.T) {
	t.Parallel()

	if !(skip.Set{}).Has(skip.DeviceErrors) || (skip.Set{}).On() != "" {
		t.Error("an extra is on though nothing turned it on")
	}

	on, err := skip.TurnOn(" device-errors, Slot-Marks")
	if err != nil {
		t.Fatal(err)
	}
	if on.Has(skip.DeviceErrors) || on.Has(skip.SlotMarks) || !on.Has(skip.DeviceWear) || on.Has(skip.Devices) {
		t.Errorf("turning on disk errors and slot marks gives %q", on.On())
	}
	if on.On() != "device-errors, slot-marks" || on.String() != "" {
		t.Errorf("turning on disk errors and slot marks reads %q, leaving out %q", on.On(), on.String())
	}

	every, err := skip.TurnOn("all")
	if err != nil || every.On() != skip.Everything().On() || every.Has(skip.EnclosurePages) {
		t.Errorf("turning on all gives %q (%v)", every.On(), err)
	}

	if _, err := skip.TurnOn("devices"); err == nil || !strings.Contains(err.Error(), "device-errors") {
		t.Errorf("turning on the disks = %v, want it refused, naming the extras", err)
	}

	// an extra is left out with what it is within
	every[skip.Devices] = true
	if !every.Has(skip.DeviceErrors) || every.Has(skip.SlotMarks) {
		t.Errorf("leaving out the disks leaves on %q", every.On())
	}

	// naming an extra as the only part to ask about turns it on, and keeps what it is within
	only, err := skip.AllBut("device-links")
	if err != nil {
		t.Fatal(err)
	}
	if only.Has(skip.DeviceLinks) || only.Has(skip.Devices) || !only.Has(skip.DeviceErrors) || !only.Has(skip.Cards) {
		t.Errorf("asking about the disks' links alone leaves out %q and turns on %q", only.String(), only.On())
	}
}
