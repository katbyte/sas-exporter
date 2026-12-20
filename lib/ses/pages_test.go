package ses_test

import (
	"encoding/binary"
	"reflect"
	"testing"

	"github.com/katbyte/sas-exporter/lib/ses"
)

// marked is the marks that are set, by name.
func marked(marks []ses.Problem) []string {
	var out []string
	for _, m := range marks {
		if m.Set {
			out = append(out, m.Name)
		}
	}

	return out
}

// A slot's marks are read from its four bytes of status, an array slot's with what only it says; anything else has none.
func TestASlotsMarks(t *testing.T) {
	t.Parallel()

	plain := ses.Element{Kind: ses.KindDeviceSlot, Status: [4]byte{0x41, 5, 0x40, 0x08}}
	if got, want := marked(plain.Marks()), []string{"predicted_failure", "do_not_remove", "bypassed"}; !reflect.DeepEqual(got, want) {
		t.Errorf("a slot expected to fail, not to be pulled and bypassed reads as %v, want %v", got, want)
	}
	if len(plain.Marks()) != 10 {
		t.Errorf("a plain slot has %d marks, want 10", len(plain.Marks()))
	}

	array := ses.Element{Kind: ses.KindArrayDeviceSlot, Status: [4]byte{0x01, 0xa2, 0, 0}}
	if got, want := marked(array.Marks()), []string{"ok", "hot_spare", "rebuilding"}; !reflect.DeepEqual(got, want) {
		t.Errorf("an array slot that is a spare being rebuilt reads as %v, want %v", got, want)
	}

	if fan := (ses.Element{Kind: ses.KindCooling}); fan.Marks() != nil {
		t.Error("a fan has a slot's marks")
	}
}

// subenclosures lays out a page with one entry for each enclosure.
func subenclosures(page byte, entries ...[]byte) []byte {
	sent := []byte{page, byte(len(entries) - 1), 0, 0, 0, 0, 0, 1} //nolint:gosec // G115: a test page has few entries
	for _, e := range entries {
		sent = append(sent, e...)
	}
	binary.BigEndian.PutUint16(sent[2:], uint16(len(sent)-4)) //nolint:gosec // G115: a test page is short

	return sent
}

// text is one entry of the help text or the maker's string.
func text(id byte, words string) []byte {
	return append([]byte{0, id, 0, byte(len(words))}, words...) //nolint:gosec // G115: a test entry is short
}

// The pages an enclosure has, its help text, its maker's string, its nicknames and the state of its firmware are each read for every enclosure it
// speaks for; a string that is not text comes as hex, and an empty nickname is left out.
func TestAnEnclosuresOtherPages(t *testing.T) {
	t.Parallel()

	if pages, err := ses.Supported([]byte{0x00, 0, 0, 3, 0x00, 0x01, 0x02}); err != nil || !reflect.DeepEqual(pages, []byte{0, 1, 2}) {
		t.Errorf("the pages it has read as % x (%v)", pages, err)
	}

	help, err := ses.Texts(ses.PageHelp, subenclosures(ses.PageHelp, text(0, "  backplane ok  "), text(1, "")))
	if err != nil || !reflect.DeepEqual(help, []ses.Text{{Subenclosure: 0, Text: "backplane ok"}}) {
		t.Errorf("the help text reads as %+v (%v)", help, err)
	}

	strings, err := ses.Texts(ses.PageString, subenclosures(ses.PageString, text(0, "\x01\x02")))
	if err != nil || !reflect.DeepEqual(strings, []ses.Text{{Subenclosure: 0, Text: "0102"}}) {
		t.Errorf("a string that is not text reads as %+v (%v)", strings, err)
	}

	nickname := func(id byte, name string) []byte {
		e := make([]byte, 40)
		e[1] = id
		copy(e[8:], name)

		return e
	}
	names, err := ses.Nicknames(subenclosures(ses.PageNickname, nickname(0, "front"), nickname(1, "")))
	if err != nil || !reflect.DeepEqual(names, []ses.Text{{Subenclosure: 0, Text: "front"}}) {
		t.Errorf("the nicknames read as %+v (%v)", names, err)
	}

	firmware, err := ses.FirmwareStates(subenclosures(ses.PageFirmware, []byte{0, 0, 0x11, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, []byte{0, 1, 0x99, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}))
	if want := []ses.Firmware{{Subenclosure: 0, Status: "complete_after_reset", Code: 0x11}, {Subenclosure: 1, Status: "status_99", Code: 0x99}}; err != nil || !reflect.DeepEqual(firmware, want) {
		t.Errorf("the firmware reads as %+v (%v), want %+v", firmware, err, want)
	}

	if _, err := ses.Nicknames(subenclosures(ses.PageHelp)); err == nil {
		t.Error("a page of help text was read as nicknames")
	}
}
