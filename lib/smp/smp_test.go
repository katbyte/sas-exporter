package smp_test

import (
	"encoding/binary"
	"errors"
	"reflect"
	"testing"

	"github.com/katbyte/sas-exporter/lib/smp"
)

// Every question only reads, and leaves room for the check at its end.
func TestTheQuestionsOnlyRead(t *testing.T) {
	t.Parallel()

	for name, q := range map[string][]byte{"phy events": smp.PhyEvents(12), "faults": smp.SelfConfig(), "notices": smp.Broadcasts(smp.BroadcastSES)} {
		if q[0] != 0x40 || q[1] >= smp.Reporting || len(q) != 4+4*int(q[3])+4 || q[2] != 0xff {
			t.Errorf("%s is asked as % x", name, q)
		}
	}
	if smp.PhyEvents(12)[9] != 12 || smp.Broadcasts(smp.BroadcastSES)[4] != 3 {
		t.Error("a question does not say which phy or which kind it is about")
	}
}

// answered is an expander's answer to a question: the frame's header and what follows.
func answered(function byte, rest ...byte) []byte {
	return append([]byte{0x41, function, 0, 0}, rest...)
}

// What a phy counts is read by name and kind, its peaks put into seconds where they are times.
func TestAPhysEvents(t *testing.T) {
	t.Parallel()

	event := func(source byte, value uint32) []byte {
		e := make([]byte, 12)
		e[3] = source
		binary.BigEndian.PutUint32(e[4:], value)

		return e
	}

	sent := answered(0x14, 0, 7, 0, 0, 0, 5, 0, 0, 0, 0, 3, 6)
	for _, e := range [][]byte{event(0x01, 9), event(0x2b, 0x0104), event(0x2c, 0x8002), event(0x2d, 1500), event(0x00, 0), event(0x99, 4)} {
		sent = append(sent, e...)
	}

	phy, got, err := smp.ReadPhyEvents(sent)
	if err != nil || phy != 5 {
		t.Fatalf("phy %d (%v)", phy, err)
	}
	want := []smp.Event{
		{Name: "invalid_dword", Kind: smp.Counted, Value: 9},
		{Name: "blocked_pathways", Kind: smp.PeakCount, Value: 4},
		{Name: "arbitration_wait", Kind: smp.PeakSeconds, Value: 0.035},
		{Name: "arbitration", Kind: smp.PeakSeconds, Value: 0.0015},
		{Name: "source_99", Kind: smp.Counted, Value: 4},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the events read as %+v, want %+v", got, want)
	}

	// as data's expanders answer: four places for events, none set up
	unset := answered(0x14, 0, 7, 0, 0, 0, 5, 0, 0, 0, 0, 3, 4)
	unset = append(unset, make([]byte, 48)...)
	if phy, got, err := smp.ReadPhyEvents(unset); !errors.Is(err, smp.ErrNone) || phy != 5 || got != nil {
		t.Errorf("a phy with nothing set up = phy %d, %v (%v), want it said to have none", phy, got, err)
	}
}

// An expander that has no such phy, does not know the question or keeps no notices of a kind says so, and that is told from one that refused.
func TestWhatAnExpanderDoesNotHave(t *testing.T) {
	t.Parallel()

	for _, result := range []byte{0x01, 0x10, 0x11, 0x16, 0x17, 0x2a} {
		sent := answered(0x14, make([]byte, 12)...)
		sent[2] = result
		if _, _, err := smp.ReadPhyEvents(sent); !errors.Is(err, smp.ErrNone) {
			t.Errorf("result %#02x = %v, want the expander having no such thing", result, err)
		}
	}

	refused := answered(0x14, make([]byte, 12)...)
	refused[2] = 0x02
	if _, _, err := smp.ReadPhyEvents(refused); err == nil || errors.Is(err, smp.ErrNone) {
		t.Errorf("a question the expander failed = %v, want it refused", err)
	}
	if _, _, err := smp.ReadPhyEvents(answered(0x03, make([]byte, 12)...)); err == nil {
		t.Error("an answer to another question was read")
	}
	if _, _, err := smp.ReadPhyEvents([]byte{0x41, 0x14}); !errors.Is(err, smp.ErrShort) {
		t.Errorf("two bytes = %v, want it cut off", err)
	}
}

// The faults an expander has recorded are counted, and the latest named.
func TestAnExpandersFaults(t *testing.T) {
	t.Parallel()

	sent := answered(0x03, 0, 1, 0, 1, 0, 2, 0, 2, 4, 0, 0, 0, 0, 0, 0, 2)
	first, second := make([]byte, 16), make([]byte, 16)
	first[0], second[0] = 0x41, 0x21
	sent = append(append(sent, first...), second...)

	got, err := smp.ReadSelfConfig(sent)
	if err != nil || got != (smp.SelfConfigFaults{Recorded: 2, Latest: "lost_dword_sync"}) {
		t.Errorf("the faults read as %+v (%v)", got, err)
	}

	none, err := smp.ReadSelfConfig(answered(0x03, make([]byte, 16)...))
	if err != nil || none != (smp.SelfConfigFaults{}) {
		t.Errorf("an expander with no faults reads as %+v (%v)", none, err)
	}
}

// Each notice of change is read by kind, phy and reason, and one from no phy in particular is told apart.
func TestAnExpandersNotices(t *testing.T) {
	t.Parallel()

	sent := answered(0x06, 0, 1, 0, 0, 0, 0, 2, 2)
	sent = append(sent, 0x00, 4, 1, 0, 0, 9, 0, 0, 0x03, 0xff, 0, 0, 1, 0, 0, 0)

	got, err := smp.ReadBroadcasts(sent)
	want := []smp.Broadcast{{Kind: "change", Phy: 4, Reason: 1, Count: 9}, {Kind: "ses", Phy: -1, Reason: 0, Count: 256}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the notices read as %+v (%v), want %+v", got, err, want)
	}
}
