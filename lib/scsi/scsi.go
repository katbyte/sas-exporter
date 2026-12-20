// Package scsi is the questions a disk is asked about itself beyond how it is, and what its answers mean: a page of what it says of itself, of its
// settings, or of what it has counted, and how many bad blocks it has found. Every one of them only reads.
package scsi

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/katbyte/sas-exporter/lib/sense"
)

// The commands, by the numbers the standard gives them.
const (
	Inquiry     = 0x12
	ModeSense   = 0x5a
	LogSense    = 0x4d
	ReadDefects = 0x37
)

// The pages asked for, by the numbers the standard gives them.
const (
	// VPDPower is what power states a disk has and how long it takes to come back from each.
	VPDPower = 0x8a
	// ModePower is which of a disk's power timers are on, and how long each is.
	ModePower = 0x1a

	LogWriteErrors   = 0x02
	LogReadErrors    = 0x03
	LogVerifyErrors  = 0x05
	LogOtherErrors   = 0x06
	LogCycles        = 0x0e
	LogWear          = 0x11
	LogPorts         = 0x18
	LogTransitions   = 0x1a
	LogInformational = 0x2f
)

// The most each answer is let be: a page of what a disk says of itself or of its settings is a few dozen bytes, and of its logs a few hundred.
const (
	smallAnswer = 252
	logAnswer   = 4092
	// DefectsAnswer is only the header of the list of bad blocks, which says how long the list is.
	DefectsAnswer = 4
)

// VPD asks for one page of what a disk says of itself, and how much room there is for the answer.
func VPD(page byte) (command []byte, room int) {
	return []byte{Inquiry, 0x01, page, 0, smallAnswer, 0}, smallAnswer
}

// Mode asks for one page of a disk's settings as they are now, without the description of its blocks that comes before it.
func Mode(page byte) (command []byte, room int) {
	return []byte{ModeSense, 0x08, page & 0x3f, 0, 0, 0, 0, 0, smallAnswer, 0}, smallAnswer
}

// Log asks for one page of what a disk has counted, as the counts stand since it was made.
func Log(page byte) (command []byte, room int) {
	return []byte{LogSense, 0, 0x40 | page&0x3f, 0, 0, 0, 0, logAnswer >> 8, logAnswer & 0xff, 0}, logAnswer
}

// Defects asks how many bad blocks a disk has found since it was made: the header of that list alone, which says how long the list is.
func Defects() (command []byte, room int) {
	// the list found since it was made, with each block given as where it is from the index
	return []byte{ReadDefects, 0, 0x08 | 0x04, 0, 0, 0, 0, 0, DefectsAnswer, 0}, DefectsAnswer
}

// ErrShort is an answer cut off before what it says it holds.
var ErrShort = errors.New("the answer is cut off")

// Parameter is one thing a log page counts, by the number the page gives it, and its value as the disk sent it.
type Parameter struct {
	Code  uint16
	Value []byte
}

// Count is a parameter's value as a number, and false for one too long to be one or with nothing in it.
func (p Parameter) Count() (uint64, bool) {
	if len(p.Value) == 0 || len(p.Value) > 8 {
		return 0, false
	}

	var n uint64
	for _, b := range p.Value {
		n = n<<8 | uint64(b)
	}

	return n, true
}

// Parameters reads a page of a disk's logs into its parameters, and checks it is the page asked for. A page cut off keeps the parameters before
// the cut.
func Parameters(page byte, sent []byte) ([]Parameter, error) {
	if len(sent) < 4 {
		return nil, fmt.Errorf("log page %#02x: %w", page, ErrShort)
	}
	if sent[0]&0x3f != page {
		return nil, fmt.Errorf("the disk answered with log page %#02x when asked for page %#02x", sent[0]&0x3f, page)
	}

	end := min(4+int(binary.BigEndian.Uint16(sent[2:])), len(sent))
	var out []Parameter
	for at := 4; at+4 <= end; {
		next := at + 4 + int(sent[at+3])
		if next > end {
			break
		}

		out = append(out, Parameter{Code: binary.BigEndian.Uint16(sent[at:]), Value: sent[at+4 : next]})
		at = next
	}

	return out, nil
}

// Count is one number a disk has counted, by what it counts.
type Count struct {
	Name  string
	Value uint64
}

// transitionStates is the power state each count of transitions is for, by its parameter's number.
var transitionStates = map[uint16]string{1: sense.Active, 2: sense.Idle, 3: sense.IdleB, 4: sense.IdleC, 8: sense.Standby, 9: sense.StandbyY}

// Transitions is how many times a disk has gone into each power state, from its page of them, named as the power state is.
func Transitions(params []Parameter) []Count {
	return counts(params, transitionStates)
}

// Bytes is the count among a disk's error counts that is not of errors: how many bytes it read, wrote or verified.
const Bytes = "bytes"

// errorCounts is what each count of a page of errors counts, by its parameter's number.
var errorCounts = map[uint16]string{0: "corrected_at_once", 1: "corrected_with_delay", 2: "repeated", 3: "corrected", 4: "correction_runs", 5: Bytes, 6: "uncorrected"}

// Errors is a disk's counts of errors in reading, writing or checking what it holds, from the page for that, named for what each counts.
func Errors(params []Parameter) []Count {
	return counts(params, errorCounts)
}

// OtherErrors is how many errors a disk has had that were not in reading or writing what it holds, from its page of them.
func OtherErrors(params []Parameter) []Count {
	return counts(params, map[uint16]string{0: "other"})
}

// counts is each parameter with a name, as a number.
func counts(params []Parameter, names map[uint16]string) []Count {
	var out []Count
	for _, p := range params {
		name, named := names[p.Code]
		if value, ok := p.Count(); named && ok {
			out = append(out, Count{Name: name, Value: value})
		}
	}

	return out
}

// Cycles is how many times a disk has started and stopped, and parked its heads and taken them up again, beside how many of each it was made for.
// Each is nil for a disk that does not say.
type Cycles struct {
	StartStop       *uint64
	StartStopLimit  *uint64
	LoadUnload      *uint64
	LoadUnloadLimit *uint64
}

// ReadCycles reads a disk's cycles from its page of them.
func ReadCycles(params []Parameter) Cycles {
	var c Cycles
	for _, p := range params {
		value, ok := p.Count()
		if !ok || len(p.Value) != 4 {
			continue
		}

		switch p.Code {
		case 3:
			c.StartStopLimit = &value
		case 4:
			c.StartStop = &value
		case 5:
			c.LoadUnloadLimit = &value
		case 6:
			c.LoadUnload = &value
		}
	}

	return c
}

// Wear is how much of a solid state disk's life is used as a share, from its page of that: 1 is all it was made for, and more is past it. False
// for a disk that does not say.
func Wear(params []Parameter) (float64, bool) {
	for _, p := range params {
		if p.Code == 1 && len(p.Value) >= 4 {
			return float64(p.Value[3]) / 100, true
		}
	}

	return 0, false
}

// Failing says whether a disk expects to fail, from its page of what it has noticed: it gives a reason when it does. False for ok when the page
// does not say.
func Failing(params []Parameter) (failing, ok bool) {
	for _, p := range params {
		if p.Code == 0 && len(p.Value) >= 2 {
			return p.Value[0] != 0, true
		}
	}

	return false, false
}

// PortPhy is one phy of one of a disk's ports, and what it has counted going wrong on its link, as a card's or an expander's phy counts.
type PortPhy struct {
	// Port is the port's number on the disk, from 1, and Phy the phy's own number.
	Port   int
	Phy    int
	Counts [4]uint32
}

// Ports reads each phy of a SAS disk's ports from its page of them: the words that arrived garbled or unbalanced, the times it lost its place in
// what was arriving, and the times its link failed to come back after a reset.
func Ports(params []Parameter) []PortPhy {
	var out []PortPhy
	for _, p := range params {
		// a port's parameter says which protocol it speaks, how many phys it has, and then each of them
		if len(p.Value) < 4 || p.Value[0]&0x0f != sasProtocol {
			continue
		}

		for at, phys := 4, int(p.Value[3]); phys > 0 && at+48 <= len(p.Value); phys-- {
			// a disk from before the length was given gives none
			length := max(int(p.Value[at+3])+4, 48)

			phy := PortPhy{Port: int(p.Code), Phy: int(p.Value[at+1])}
			for i := range phy.Counts {
				phy.Counts[i] = binary.BigEndian.Uint32(p.Value[at+32+4*i:])
			}

			out = append(out, phy)
			at += length
		}
	}

	return out
}

// sasProtocol is the number a port gives for speaking SAS.
const sasProtocol = 6

// Condition is one power state of a disk, and what it says of it. Each is nil where the disk did not say.
type Condition struct {
	State string
	// Supported says the disk has the state, Enabled that its timer for it is on, and Timer how long it waits with nothing to do before going into
	// it, in seconds. Recovery is how long it takes to come back from it, in seconds.
	Supported *bool
	Enabled   *bool
	Timer     *float64
	Recovery  *float64
}

// States is the states named in what a disk says of its power, from the most awake.
var States = []string{sense.Idle, sense.IdleB, sense.IdleC, sense.StandbyY, sense.Standby, sense.Stopped}

// PowerStates reads which power states a disk has and how long each takes to come back from, from the page of what it says of itself about that.
func PowerStates(sent []byte) (map[string]*Condition, error) {
	if len(sent) < 18 {
		return nil, fmt.Errorf("the page of power states: %w", ErrShort)
	}
	if sent[1] != VPDPower {
		return nil, fmt.Errorf("the disk answered with page %#02x when asked for its power states", sent[1])
	}

	out := map[string]*Condition{}
	for _, s := range []struct {
		state string
		has   bool
		at    int
	}{
		{sense.Idle, sent[5]&0x01 != 0, 12},
		{sense.IdleB, sent[5]&0x02 != 0, 14},
		{sense.IdleC, sent[5]&0x04 != 0, 16},
		{sense.StandbyY, sent[4]&0x02 != 0, 10},
		{sense.Standby, sent[4]&0x01 != 0, 8},
		{sense.Stopped, true, 6},
	} {
		out[s.state] = &Condition{State: s.state, Supported: new(s.has), Recovery: new(float64(binary.BigEndian.Uint16(sent[s.at:])) / 1000)}
	}

	return out, nil
}

// PowerTimers reads which of a disk's power timers are on and how long each is from the page of its settings for them, into what PowerStates
// read. A disk from before the later states were named gives only the first two.
func PowerTimers(sent []byte, into map[string]*Condition) error {
	if len(sent) < 8 {
		return fmt.Errorf("the page of power settings: %w", ErrShort)
	}

	at := 8 + int(binary.BigEndian.Uint16(sent[6:]))
	if at+2 > len(sent) {
		return fmt.Errorf("the page of power settings: %w", ErrShort)
	}
	page := sent[at:min(at+2+int(sent[at+1]), len(sent))]
	if page[0]&0x3f != ModePower {
		return fmt.Errorf("the disk answered with settings page %#02x when asked for its power settings", page[0]&0x3f)
	}

	for _, t := range []struct {
		state string
		on    bool
		at    int
	}{
		{sense.Idle, len(page) > 3 && page[3]&0x02 != 0, 4},
		{sense.Standby, len(page) > 3 && page[3]&0x01 != 0, 8},
		{sense.IdleB, len(page) > 3 && page[3]&0x04 != 0, 12},
		{sense.IdleC, len(page) > 3 && page[3]&0x08 != 0, 16},
		{sense.StandbyY, len(page) > 2 && page[2]&0x01 != 0, 20},
	} {
		if t.at+4 > len(page) {
			continue
		}

		c, known := into[t.state]
		if !known {
			c = &Condition{State: t.state}
			into[t.state] = c
		}

		c.Enabled, c.Timer = new(t.on), new(float64(binary.BigEndian.Uint32(page[t.at:]))/10)
	}

	return nil
}

// defectSizes is how many bytes each block in a list of bad blocks takes, by the form the list is in. A list in the maker's own form has no size
// known here.
var defectSizes = map[byte]uint64{0: 4, 1: 8, 2: 8, 3: 8, 4: 8, 5: 8}

// DefectCount is how many bad blocks a disk has found since it was made, from the header of its list of them. False for a disk that did not give
// that list, or gave it in a form that does not say.
func DefectCount(sent []byte) (uint64, bool) {
	if len(sent) < 4 || sent[1]&0x08 == 0 {
		return 0, false
	}

	size, known := defectSizes[sent[1]&0x07]
	if !known {
		return 0, false
	}

	return uint64(binary.BigEndian.Uint16(sent[2:])) / size, true
}
