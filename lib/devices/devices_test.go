package devices

import (
	"bytes"
	"errors"
	"io/fs"
	"runtime"
	"strings"
	"testing"

	"github.com/katbyte/sas-exporter/lib/mpt"
)

// The six bytes that ask an enclosure for a page are the ones the standard gives: the command, that it names a page, which page, and how much
// room there is for the answer.
func TestTheCommandThatAsksForAPage(t *testing.T) {
	t.Parallel()

	if got, want := diagnosticCommand(0x02), [6]byte{0x1c, 0x01, 0x02, 0xff, 0xfc, 0x00}; got != want {
		t.Errorf("the command is % x, want % x", got, want)
	}
}

// The six bytes that ask a disk how it is are the ones the standard gives: the command, and how much room there is for the answer.
func TestTheCommandThatAsksADiskHowItIs(t *testing.T) {
	t.Parallel()

	if got, want := senseCommand(), [6]byte{0x03, 0x00, 0x00, 0x00, 0xfc, 0x00}; got != want {
		t.Errorf("the command is % x, want % x", got, want)
	}
}

// What comes back is as long as the room given, and the page says in its own header how much of that is the page.
func TestAPageIsAsLongAsItSays(t *testing.T) {
	t.Parallel()

	sent := append([]byte{0x02, 0x00, 0x00, 0x04, 1, 2, 3, 4}, make([]byte, 100)...)
	if got, err := diagnosticPage(0x02, sent); err != nil || !bytes.Equal(got, sent[:8]) {
		t.Errorf("the page is % x (%v), want its header and the four bytes it says follow", got, err)
	}

	// a page that says it is longer than what arrived is what arrived
	if got, err := diagnosticPage(0x02, []byte{0x02, 0x00, 0x01, 0x00, 1, 2}); err != nil || len(got) != 6 {
		t.Errorf("a page cut short is %d bytes (%v), want the 6 that arrived", len(got), err)
	}
	if _, err := diagnosticPage(0x02, []byte{0x02, 0x00}); err == nil {
		t.Error("two bytes were taken as a page")
	}
}

// The name of a device comes from the kernel, and is still never let lead anywhere but the one directory.
func TestADeviceIsNamedPlainly(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{"sg26": true, "mpt3ctl": true, "": false, ".": false, "..": false, "../sda": false, "bsg/1:0:24:0": false, `a\b`: false} {
		if plain(name) != want {
			t.Errorf("plain(%q) = %t, want %t", name, !want, want)
		}
	}
}

// A device that is not there, which is what a container given no devices sees, is said as that, so the program can tell being kept out from
// something going wrong. Off Linux nothing is asked at all.
func TestADeviceThatIsNotThere(t *testing.T) {
	t.Parallel()

	dir := Dir(t.TempDir())
	want := fs.ErrNotExist
	if runtime.GOOS != "linux" {
		want = errors.ErrUnsupported
	}

	if _, err := dir.Diagnostic(t.Context(), "sg26", 0x01); !errors.Is(err, want) {
		t.Errorf("an enclosure with no device = %v, want %v", err, want)
	}
	if _, err := dir.Sense(t.Context(), "sg7"); !errors.Is(err, want) {
		t.Errorf("a disk with no device = %v, want %v", err, want)
	}
	if _, err := dir.CardPage(t.Context(), cardDriver, 0, mpt.IOUnit7); !errors.Is(err, want) && !errors.Is(err, errors.ErrUnsupported) {
		t.Errorf("a card with no device = %v, want %v", err, want)
	}
}

// A device that says it cannot take the command is told from one that failed, and one that only had to try again gave a good answer.
func TestARefusal(t *testing.T) {
	t.Parallel()

	// the answer a disk gives for why, in the older layout: the kind, then what it is about
	why := func(key byte) []byte {
		s := make([]byte, 18)
		s[0], s[2], s[7], s[12] = 0x70, key, 10, 0x24

		return s
	}

	noSuch := &RefusalError{Path: "/dev/sg7", Status: statusCheck, Driver: 0x08, Sense: why(keyIllegalRequest)}
	if !errors.Is(noSuch, ErrNoSuch) || noSuch.recovered() || !strings.Contains(noSuch.Error(), "/dev/sg7") {
		t.Errorf("a disk with no such page = %v, want it told as having none", noSuch)
	}

	failed := &RefusalError{Path: "/dev/sg7", Status: statusCheck, Sense: why(0x4)}
	if errors.Is(failed, ErrNoSuch) || failed.recovered() {
		t.Errorf("a disk that failed = %v, want it not taken for one with no such page", failed)
	}

	if again := (&RefusalError{Status: statusCheck, Sense: why(keyRecovered)}); !again.recovered() {
		t.Error("a disk that had to try again was taken to have failed")
	}
	if lost := (&RefusalError{Status: statusCheck, Host: 0x01, Sense: why(keyRecovered)}); lost.recovered() {
		t.Error("a command the card lost was taken for a good answer")
	}
	if silent := (&RefusalError{Status: statusCheck}); errors.Is(silent, ErrNoSuch) || silent.recovered() {
		t.Error("a refusal that says nothing of why was read as saying something")
	}
}

// Only commands and questions that read are let through, and each leaves room for an answer.
func TestOnlyWhatReads(t *testing.T) {
	t.Parallel()

	for _, command := range [][]byte{{0x12, 1, 0x8a, 0, 252, 0}, {0x4d, 0, 0x4e}, {0x5a}, {0x37}, {0x03}, {0x1c}} {
		if err := asking(command, 252); err != nil {
			t.Errorf("% x was refused: %v", command, err)
		}
	}
	for _, command := range [][]byte{nil, {0x2a}, {0x0a}, {0x35}, {0x55}, {0x1d}, {0x3b}} {
		if err := asking(command, 252); err == nil {
			t.Errorf("% x was let through", command)
		}
	}
	if asking([]byte{0x4d}, 0) == nil || asking([]byte{0x4d}, 1<<20) == nil {
		t.Error("a command with no room, or too much, for an answer was let through")
	}

	if err := askingExpander([]byte{0x40, 0x14, 0xff, 2}); err != nil {
		t.Errorf("asking for a phy's events was refused: %v", err)
	}
	if askingExpander([]byte{0x40, 0x91, 0, 9}) == nil || askingExpander([]byte{0x40}) == nil {
		t.Error("a question that changes a phy, or one cut off, was let through")
	}
}
