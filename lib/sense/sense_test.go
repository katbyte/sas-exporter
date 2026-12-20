package sense_test

import (
	"testing"

	"github.com/katbyte/sas-exporter/lib/sense"
)

// fixed is an answer in the older layout: the kind in the third byte, and what it is about in the thirteenth and fourteenth.
func fixed(key, code, qualifier byte) []byte {
	sent := make([]byte, 18)
	sent[0], sent[2], sent[7], sent[12], sent[13] = 0x70, key, 10, code, qualifier

	return sent
}

// Each state a disk can name is read as that state, with what put the disk there when it says.
func TestThePowerStateADiskNames(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		key, code, qualifier byte
		state, by            string
	}{
		{0x0, 0x00, 0x00, sense.Active, ""},
		{0x0, 0x5e, 0x00, sense.LowPower, ""},
		{0x0, 0x5e, 0x01, sense.Idle, sense.ByTimer},
		{0x0, 0x5e, 0x02, sense.Standby, sense.ByTimer},
		{0x0, 0x5e, 0x03, sense.Idle, sense.ByCommand},
		{0x0, 0x5e, 0x04, sense.Standby, sense.ByCommand},
		{0x0, 0x5e, 0x05, sense.IdleB, sense.ByTimer},
		{0x0, 0x5e, 0x06, sense.IdleB, sense.ByCommand},
		{0x0, 0x5e, 0x07, sense.IdleC, sense.ByTimer},
		{0x0, 0x5e, 0x08, sense.IdleC, sense.ByCommand},
		{0x0, 0x5e, 0x09, sense.StandbyY, sense.ByTimer},
		{0x0, 0x5e, 0x0a, sense.StandbyY, sense.ByCommand},
		{0x2, 0x04, 0x01, sense.Starting, ""},
		{0x2, 0x04, 0x02, sense.Stopped, ""},
		{0x2, 0x04, 0x11, sense.SpinupHold, ""},

		// an answer about something else says nothing of the disk's power: a failure it expects, a format under way, a state with no name here
		{0x0, 0x5d, 0x00, sense.Other, ""},
		{0x2, 0x04, 0x04, sense.Other, ""},
		{0x0, 0x5e, 0x41, sense.Other, ""},
		{0x3, 0x11, 0x00, sense.Other, ""},
	} {
		answer, err := sense.Parse(fixed(c.key, c.code, c.qualifier))
		if err != nil {
			t.Errorf("%#x %02x/%02x: %v", c.key, c.code, c.qualifier, err)

			continue
		}

		if state, by := answer.Power(); state != c.state || by != c.by {
			t.Errorf("%#x %02x/%02x is %q by %q, want %q by %q", c.key, c.code, c.qualifier, state, by, c.state, c.by)
		}
	}
}

// A disk may answer in either layout, and both are read the same.
func TestBothLayoutsOfAnAnswer(t *testing.T) {
	t.Parallel()

	want := sense.Answer{Key: 0x0, Code: 0x5e, Qualifier: 0x07}
	for name, sent := range map[string][]byte{
		"the older layout":                fixed(0x0, 0x5e, 0x07),
		"the older layout, put off":       append([]byte{0x71}, fixed(0x0, 0x5e, 0x07)[1:]...),
		"the newer layout":                {0x72, 0x00, 0x5e, 0x07, 0, 0, 0, 0},
		"the newer layout, put off":       {0x73, 0x00, 0x5e, 0x07, 0, 0, 0, 0},
		"with the bit that says it holds": append([]byte{0xf0}, fixed(0x0, 0x5e, 0x07)[1:]...),
	} {
		if got, err := sense.Parse(sent); err != nil || got != want {
			t.Errorf("%s reads as %+v (%v), want %+v", name, got, err, want)
		}
	}

	// cut short of what it is about, an answer still says what kind it is
	if got, err := sense.Parse([]byte{0x70, 0x00, 0x02, 0x00}); err != nil || got != (sense.Answer{Key: 0x2}) {
		t.Errorf("an answer cut short reads as %+v (%v), want its kind alone", got, err)
	}
}

// What is not an answer is refused rather than read as a disk that is awake.
func TestWhatIsNoAnswer(t *testing.T) {
	t.Parallel()

	for name, sent := range map[string][]byte{"nothing": nil, "two bytes": {0x70, 0x00}, "three bytes of the newer layout": {0x72, 0x00, 0x5e}, "another layout": make([]byte, 18)} {
		if got, err := sense.Parse(sent); err == nil {
			t.Errorf("%s was read as %+v", name, got)
		}
	}
}

// News a disk had been waiting to give comes in place of how it is, so it is asked again.
func TestNewsInPlaceOfAnAnswer(t *testing.T) {
	t.Parallel()

	news, err := sense.Parse(fixed(0x6, 0x29, 0x00))
	if err != nil || !news.Again() {
		t.Errorf("a disk saying it was restarted = %+v (%v), want it asked again", news, err)
	}
	if state, _ := news.Power(); state != sense.Other {
		t.Errorf("a disk saying it was restarted reads as %q, want nothing said of its power", state)
	}

	if awake, _ := sense.Parse(fixed(0x0, 0x00, 0x00)); awake.Again() {
		t.Error("a disk that said how it is would be asked again")
	}
}

// A disk part way through something says what and how far, in either layout, and an answer that does not say gives nothing.
func TestSomethingUnderWay(t *testing.T) {
	t.Parallel()

	selfTest := fixed(0x2, 0x04, 0x09)
	selfTest[15], selfTest[16], selfTest[17] = 0x80, 0x40, 0x00
	answer, err := sense.Parse(selfTest)
	if err != nil {
		t.Fatal(err)
	}
	if operation, done, ok := answer.Progress(); !ok || operation != sense.SelfTest || done != 0.25 {
		t.Errorf("a disk a quarter through a self-test reads as %s %v (%t)", operation, done, ok)
	}

	if answer, err := sense.Parse([]byte{0x72, 0x02, 0x04, 0x04, 0, 0, 0, 8, 0x02, 0x06, 0, 0, 0x80, 0x80, 0x00, 0}); err != nil {
		t.Fatal(err)
	} else if operation, done, ok := answer.Progress(); !ok || operation != sense.Format || done != 0.5 {
		t.Errorf("a disk half through a format, in the newer layout, reads as %s %v (%t)", operation, done, ok)
	}

	if awake, _ := sense.Parse(fixed(0x0, 0x00, 0x00)); func() bool { _, _, ok := awake.Progress(); return ok }() {
		t.Error("a disk that is awake and doing nothing says it is part way through something")
	}
}
