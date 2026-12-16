package sysfs_test

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/katbyte/sas-exporter/lib/poll"
	"github.com/katbyte/sas-exporter/lib/skip"
	"github.com/katbyte/sas-exporter/lib/sysfs"
	"github.com/katbyte/sas-exporter/lib/sysfs/sysfstest"
)

// answer is what a disk sends back when asked how it is: the kind of answer and what it is about, in the older layout.
func answer(key, code, qualifier byte) []byte {
	sent := make([]byte, 18)
	sent[0], sent[2], sent[7], sent[12], sent[13] = 0x70, key, 10, code, qualifier

	return sent
}

// Answers a disk gives: awake, slowed by its own timer, stopped by a command, and news of a restart.
var (
	awake     = answer(0x0, 0x00, 0x00)
	slowed    = answer(0x0, 0x5e, 0x07)
	stopped   = answer(0x2, 0x04, 0x02)
	restarted = answer(0x6, 0x29, 0x00)
)

// disks stands in for the disks themselves: each answers with what it was given, one after another and the last from then on, by the name of the
// device it is asked through. It notes which were asked.
type disks struct {
	answers map[string][][]byte
	// failing is what asking that disk fails with, after taking that long
	failing map[string]error
	took    time.Duration
	asked   []string
}

func (d *disks) devices() sysfs.Devices {
	return sysfs.Devices{Sense: func(_ context.Context, device string) ([]byte, error) {
		d.asked = append(d.asked, device)
		if err := d.failing[device]; err != nil {
			time.Sleep(d.took)

			return nil, err
		}

		given := d.answers[device]
		if len(given) == 0 {
			return nil, fs.ErrNotExist
		}
		if len(given) > 1 {
			d.answers[device] = given[1:]
		}

		return given[0], nil
	}}
}

// shelfOfDisks is a card with a backplane behind it holding three SAS disks and its own enclosure, and the devices each disk is asked through.
func shelfOfDisks(t *testing.T) (tree *sysfstest.Tree, dirs, devices []string) {
	t.Helper()

	tree = sysfstest.New(t)
	node := tree.Card(1)
	node.Phys(0, 3, sysfstest.Rate12)
	backplane := node.Expander(0, 1, 2, 3)
	backplane.Phys(0, 3, sysfstest.Rate12)
	for i, name := range []string{"sda", "sdb", "sdc"} {
		dirs = append(dirs, backplane.Disk(i, name, "Z000000"+string(rune('1'+i))))
		devices = append(devices, tree.Generic(dirs[i]))
	}
	backplane.Enclosure(3)

	return tree, dirs, devices
}

// Each SAS disk is asked how it is and says what power state it is in, under its serial number and the kernel's name for it. The enclosure's own
// processor is not asked.
func TestThePowerStateEachDiskSaysItIsIn(t *testing.T) {
	t.Parallel()

	tree, _, devices := shelfOfDisks(t)
	d := &disks{answers: map[string][][]byte{devices[0]: {awake}, devices[1]: {slowed}, devices[2]: {stopped}}}

	got, err := sysfs.New(tree.Root, d.devices()).Sensors(t.Context(), card)
	if err != nil || got.Unread != nil || got.Unavailable != "" {
		t.Fatalf("sensors: %v, with %v unread and %q unavailable; want none of those", err, got.Unread, got.Unavailable)
	}

	want := []poll.DevicePower{{Serial: "Z0000001", Disk: "sda", State: "active"}, {Serial: "Z0000002", Disk: "sdb", State: "idle_c", By: "timer"}, {Serial: "Z0000003", Disk: "sdc", State: "stopped"}}
	slices.SortFunc(got.Power, func(a, b poll.DevicePower) int { return strings.Compare(a.Disk, b.Disk) })
	if !slices.Equal(got.Power, want) {
		t.Errorf("power = %+v, want %+v", got.Power, want)
	}
	if len(d.asked) != 3 || got.Nothing() {
		t.Errorf("%d questions were put (%v), want one of each disk and none of the enclosure", len(d.asked), d.asked)
	}
}

// A SATA disk on a SAS card is answered for by the card, which may say it is awake when it is not, so it is not asked. Nor is anything when the
// part is left out.
func TestWhatIsNotAskedItsPowerState(t *testing.T) {
	t.Parallel()

	tree, dirs, devices := shelfOfDisks(t)
	tree.SATA(dirs[1])
	d := &disks{answers: map[string][][]byte{devices[0]: {awake}, devices[1]: {awake}, devices[2]: {awake}}}

	got, err := sysfs.New(tree.Root, d.devices()).Sensors(t.Context(), card)
	if err != nil || len(got.Power) != 2 || slices.Contains(d.asked, devices[1]) {
		t.Errorf("with a SATA disk among them: %v, %+v, asked %v; want the two SAS disks alone", err, got.Power, d.asked)
	}

	d.asked = nil
	got, err = sysfs.New(tree.Root, d.devices()).Skipping(skip.Set{skip.Devices: true}).Sensors(t.Context(), card)
	if err != nil || !got.Nothing() || len(d.asked) != 0 {
		t.Errorf("with the disks left out: %v, %+v, asked %v; want nothing asked", err, got.Power, d.asked)
	}
}

// A disk with news it had been waiting to give, a restart, gives that in place of how it is, and is asked once more.
func TestADiskWithNewsIsAskedAgain(t *testing.T) {
	t.Parallel()

	tree, _, devices := shelfOfDisks(t)
	d := &disks{answers: map[string][][]byte{devices[0]: {restarted, slowed}, devices[1]: {restarted, restarted, restarted, awake}, devices[2]: {awake}}}

	got, err := sysfs.New(tree.Root, d.devices()).Sensors(t.Context(), card)
	if err != nil || got.Unread != nil || len(got.Power) != 3 {
		t.Fatalf("sensors: %v, %v unread, %+v; want all three disks", err, got.Unread, got.Power)
	}

	states := map[string]string{}
	for _, p := range got.Power {
		states[p.Disk] = p.State
	}
	if states["sda"] != "idle_c" || states["sdb"] != "other" || states["sdc"] != "active" || len(d.asked) != 5 {
		t.Errorf("states = %v after %d questions; want the first disk's second answer, the second given up on after two, and five questions in all", states, len(d.asked))
	}
}

// With no leave to open a disk's device nothing is read, it is said as kept out and not as a failure, and the first disk refused is the last tried.
func TestWithNoLeaveToAskTheDisks(t *testing.T) {
	t.Parallel()

	tree, _, devices := shelfOfDisks(t)
	d := &disks{failing: map[string]error{devices[0]: fs.ErrPermission, devices[1]: fs.ErrPermission, devices[2]: fs.ErrPermission}}

	got, err := sysfs.New(tree.Root, d.devices()).Sensors(t.Context(), card)
	if err != nil || got.Unread != nil || !got.Nothing() || len(d.asked) != 1 {
		t.Fatalf("sensors: %v, %v unread, %+v, %d asked; want nothing read, nothing wrong and one disk tried", err, got.Unread, got.Power, len(d.asked))
	}
	if !strings.Contains(got.Unavailable, "the disks' power states") || !strings.Contains(got.Unavailable, "permission denied") {
		t.Errorf("unavailable = %q, want the disks named with why", got.Unavailable)
	}
}

// A disk that will not answer is a failure, said as one, and the others are still read.
func TestADiskThatWillNotSay(t *testing.T) {
	t.Parallel()

	tree, _, devices := shelfOfDisks(t)
	d := &disks{answers: map[string][][]byte{devices[0]: {awake}, devices[1]: {{0x00, 0x01}}, devices[2]: {slowed}}, failing: map[string]error{devices[0]: errors.New("the disk refused")}}

	got, err := sysfs.New(tree.Root, d.devices()).Sensors(t.Context(), card)
	if err != nil || got.Unread == nil || len(got.Power) != 1 || got.Power[0].State != "idle_c" {
		t.Fatalf("sensors: %v, %v unread, %+v; want the one disk that answered and the other two said to be unread", err, got.Unread, got.Power)
	}
	if said := got.Unread.Error(); !strings.Contains(said, "the disk refused") || !strings.Contains(said, "no layout known") || !strings.Contains(said, "a disk's power state") {
		t.Errorf("unread = %q, want both disks' troubles", said)
	}
}

// A disk that takes seconds to fail has stopped answering, and the kernel sets about getting it back. So no more disks are asked that round, and
// that one is not asked again.
func TestADiskThatTakesSecondsToFail(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		tree, _, devices := shelfOfDisks(t)
		d := &disks{took: 30 * time.Second, answers: map[string][][]byte{}, failing: map[string]error{}}
		for _, device := range devices {
			d.answers[device] = [][]byte{awake}
		}

		// the disks are asked in the order the kernel lists them, so which is first is found by asking
		k := sysfs.New(tree.Root, d.devices())
		if _, err := k.Sensors(t.Context(), card); err != nil || len(d.asked) != 3 {
			t.Fatalf("sensors: %v after %d questions, want all three disks asked", err, len(d.asked))
		}
		first := d.asked[0]
		d.asked, d.failing[first] = nil, errors.New("timed out")

		got, err := k.Sensors(t.Context(), card)
		if err != nil || got.Unread == nil || len(got.Power) != 0 || len(d.asked) != 1 {
			t.Fatalf("with a disk that hangs: %v, %v unread, %+v, %d asked; want it said, and no disk asked after it", err, got.Unread, got.Power, len(d.asked))
		}
		if !strings.Contains(got.Unread.Error(), "not asked again") {
			t.Errorf("unread = %q, want it said that the disk is not asked again", got.Unread)
		}

		d.asked = nil
		got, err = k.Sensors(t.Context(), card)
		if err != nil || got.Unread != nil || len(got.Power) != 2 || slices.Contains(d.asked, first) {
			t.Errorf("the round after: %v, %v unread, %+v, asked %v; want the other two disks and the one that hung left alone", err, got.Unread, got.Power, d.asked)
		}
	})
}

// Many disks that will not say are named for the first few and counted after, so one bad round is one line and not a page.
func TestManyDisksThatWillNotSay(t *testing.T) {
	t.Parallel()

	tree := sysfstest.New(t)
	node := tree.Card(1)
	node.Phys(0, 4, sysfstest.Rate12)
	d := &disks{failing: map[string]error{}}
	for i, name := range []string{"sda", "sdb", "sdc", "sdd", "sde"} {
		d.failing[tree.Generic(node.Disk(i, name, "Z000000"+string(rune('1'+i))))] = errors.New("the disk refused")
	}

	got, err := sysfs.New(tree.Root, d.devices()).Sensors(t.Context(), card)
	if err != nil || got.Unread == nil || len(d.asked) != 5 {
		t.Fatalf("sensors: %v, %v unread, %d asked; want all five asked and said to be unread", err, got.Unread, len(d.asked))
	}
	if said := got.Unread.Error(); strings.Count(said, "the disk refused") != 3 || !strings.Contains(said, "and 2 more") {
		t.Errorf("unread = %q, want three disks named and two more counted", said)
	}
}

// A disk that goes as it is being read is no failure, and the rest are still asked.
func TestADiskThatGoesAsItIsRead(t *testing.T) {
	t.Parallel()

	tree, dirs, devices := shelfOfDisks(t)
	tree.Remove(dirs[0], "type")
	d := &disks{answers: map[string][][]byte{devices[0]: {awake}, devices[1]: {awake}, devices[2]: {slowed}}}

	got, err := sysfs.New(tree.Root, d.devices()).Sensors(t.Context(), card)
	if err != nil || got.Unread != nil || got.Unavailable != "" || len(got.Power) != 2 || slices.Contains(d.asked, devices[0]) {
		t.Errorf("with a disk gone: %v, %v unread, %q unavailable, %+v; want the other two and nothing amiss", err, got.Unread, got.Unavailable, got.Power)
	}
}
