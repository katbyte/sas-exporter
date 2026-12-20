// Package sense reads what a disk says when it is asked how it is, which is where it says what power state it is in. The question is answered by
// the disk's electronics, so asking it does not spin up a disk that is asleep.
package sense

import (
	"errors"
	"fmt"
)

// The power states a disk can say it is in, from the most awake to the least.
const (
	// Active is a disk ready to work at once.
	Active = "active"
	// Idle, IdleB and IdleC are a disk still spinning that has shut down a little more of itself at each step: by IdleC its platters have slowed.
	Idle  = "idle"
	IdleB = "idle_b"
	IdleC = "idle_c"
	// StandbyY and Standby are a disk that will wake for the next command, and whose platters have stopped by Standby.
	StandbyY = "standby_y"
	Standby  = "standby"
	// LowPower is a disk that says it is saving power and not how.
	LowPower = "low_power"
	// Stopped is a disk told to stop, which stays so until it is told to start. Starting is one spinning up, and SpinupHold one waiting for its
	// card to say it may.
	Stopped    = "stopped"
	Starting   = "starting"
	SpinupHold = "spinup_hold"
	// Other is an answer about something else, which says nothing of the disk's power.
	Other = "other"
)

// What put a disk in the state it is in.
const (
	ByTimer   = "timer"
	ByCommand = "command"
)

// The kinds of answer, as the standard numbers them, and the two subjects read here.
const (
	keyNone          = 0x0
	keyNotReady      = 0x2
	keyUnitAttention = 0x6

	codeNotReady = 0x04
	codeLowPower = 0x5e
)

// Answer is what a disk said: the kind of answer, what it is about, and which of the things it could say about that. Specific is the three
// bytes a disk may add to say more, how far through something it is among them.
type Answer struct {
	Key       byte
	Code      byte
	Qualifier byte
	Specific  [3]byte
}

// Parse reads a disk's answer, in either of the two layouts a disk may send it in.
func Parse(sent []byte) (Answer, error) {
	if len(sent) == 0 {
		return Answer{}, errors.New("the disk sent nothing back")
	}

	switch sent[0] & 0x7f {
	case 0x70, 0x71:
		if len(sent) < 3 {
			return Answer{}, fmt.Errorf("the disk sent %d bytes, too few to be an answer", len(sent))
		}

		// an answer cut short of what it is about is about nothing in particular
		a := Answer{Key: sent[2] & 0x0f}
		if len(sent) >= 14 {
			a.Code, a.Qualifier = sent[12], sent[13]
		}
		if len(sent) >= 18 {
			a.Specific = [3]byte(sent[15:18])
		}

		return a, nil
	case 0x72, 0x73:
		if len(sent) < 4 {
			return Answer{}, fmt.Errorf("the disk sent %d bytes, too few to be an answer", len(sent))
		}

		return Answer{Key: sent[1] & 0x0f, Code: sent[2], Qualifier: sent[3], Specific: specific(sent)}, nil
	}

	return Answer{}, fmt.Errorf("the disk's answer starts %#02x, which is no layout known here", sent[0])
}

// specific is the three bytes that say more in an answer in the newer layout, which keeps them in a descriptor of their own after the first eight.
func specific(sent []byte) [3]byte {
	for at := 8; at+2 <= len(sent); at += 2 + int(sent[at+1]) {
		if sent[at] == descriptorSpecific && at+7 <= len(sent) {
			return [3]byte(sent[at+4 : at+7])
		}
	}

	return [3]byte{}
}

// descriptorSpecific is the kind of descriptor the bytes that say more are in.
const descriptorSpecific = 0x02

// Again says the answer was news the disk had been waiting to give, a restart say, in place of how it is now: asked once more, it says that.
func (a Answer) Again() bool {
	return a.Key == keyUnitAttention
}

// lowPower is each state a disk saving power can name, and what put it there.
var lowPower = map[byte][2]string{
	0x00: {LowPower, ""},
	0x01: {Idle, ByTimer},
	0x02: {Standby, ByTimer},
	0x03: {Idle, ByCommand},
	0x04: {Standby, ByCommand},
	0x05: {IdleB, ByTimer},
	0x06: {IdleB, ByCommand},
	0x07: {IdleC, ByTimer},
	0x08: {IdleC, ByCommand},
	0x09: {StandbyY, ByTimer},
	0x0a: {StandbyY, ByCommand},
}

// notReady is each state a disk that is not ready can name.
var notReady = map[byte]string{
	0x01: Starting,
	0x02: Stopped,
	0x11: SpinupHold,
}

// Power is the power state the answer says the disk is in, and what put it there when the disk says: its own timer or a command. An answer about
// something else is Other.
func (a Answer) Power() (state, by string) {
	switch {
	case a.Code == codeLowPower:
		if named, known := lowPower[a.Qualifier]; known {
			return named[0], named[1]
		}
	case a.Key == keyNotReady && a.Code == codeNotReady:
		if named, known := notReady[a.Qualifier]; known {
			return named, ""
		}
	case a.Key == keyNone && a.Code == 0 && a.Qualifier == 0:
		return Active, ""
	}

	return Other, ""
}

// The things a disk can be part way through, as the page's words.
const (
	Format    = "format"
	SelfTest  = "self_test"
	Sanitize  = "sanitize"
	Operation = "operation"
)

// operations is what each answer about something under way says is under way, by its qualifier.
var operations = map[byte]string{0x04: Format, 0x07: Operation, 0x09: SelfTest, 0x1b: Sanitize}

// Progress is what the disk is part way through and how far, as a share of the whole, when the answer says. A disk says so while it formats,
// tests or erases itself.
func (a Answer) Progress() (operation string, done float64, ok bool) {
	if a.Specific[0]&0x80 == 0 || (a.Key != keyNone && a.Key != keyNotReady) {
		return "", 0, false
	}

	operation = Operation
	if named, known := operations[a.Qualifier]; known && a.Code == codeNotReady {
		operation = named
	}

	return operation, float64(uint16(a.Specific[1])<<8|uint16(a.Specific[2])) / 65536, true
}

// String is the answer as the standard's own tables list it, for a line in the log.
func (a Answer) String() string {
	return fmt.Sprintf("key %#x, %02x/%02x", a.Key, a.Code, a.Qualifier)
}
