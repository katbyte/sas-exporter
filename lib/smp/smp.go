// Package smp is the questions an expander is asked about itself, in the language a card manages expanders with, and what its answers mean:
// everything it counts on each phy, the faults it has recorded in finding what is wired to it, and the notices of change it has sent. Each only
// reads, as every question numbered below 0x80 does.
package smp

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// The kinds of frame, and the questions asked, by the numbers the standard gives them.
const (
	frameRequest  = 0x40
	frameResponse = 0x41

	functionSelfConfig = 0x03
	functionBroadcast  = 0x06
	functionPhyEvent   = 0x14

	// Reporting is the first number of a question that changes something: every question below it only reads.
	Reporting = 0x80
)

// Answer is the room left for any answer: the most an expander can send, and the four bytes that check it.
const Answer = 1028

// allocated tells the expander how much room there is, in units of four bytes past the first four and before the check.
const allocated = (Answer - 8) / 4

// The results an expander gives for something it does not have. An invalid field is how one says it keeps no notices of a kind.
const (
	resultUnknownFunction = 0x01
	resultNoPhy           = 0x10
	resultNoIndex         = 0x11
	resultPhyVacant       = 0x16
	resultUnknownSource   = 0x17
	resultInvalidField    = 0x2a
)

// ErrNone is an expander that says it has no such thing: a question it does not know, a phy it does not have or that has nothing in it, or a
// kind of notice it does not keep.
var ErrNone = errors.New("the expander has no such thing")

// ErrShort is an answer cut off before what it says it holds.
var ErrShort = errors.New("the answer is cut off")

// PhyEvents asks for everything an expander counts on one of its phys. Each question ends with room for the check, which the card fills in.
func PhyEvents(phy int) []byte {
	return []byte{frameRequest, functionPhyEvent, allocated, 2, 0, 0, 0, 0, 0, byte(phy), 0, 0, 0, 0, 0, 0} //nolint:gosec // G115: an expander has at most 255 phys
}

// SelfConfig asks for the faults an expander has recorded in finding what is wired to it, from the first.
func SelfConfig() []byte {
	return []byte{frameRequest, functionSelfConfig, allocated, 1, 0, 0, 0, 1, 0, 0, 0, 0}
}

// Broadcasts asks how many notices of one kind of change an expander has sent.
func Broadcasts(kind byte) []byte {
	return []byte{frameRequest, functionBroadcast, allocated, 1, kind & 0x0f, 0, 0, 0, 0, 0, 0, 0}
}

// Result says whether an expander took a question: nil when it did, ErrNone when it has no such thing, and an error saying so when it refused.
func Result(sent []byte) error {
	if len(sent) < 4 {
		return ErrShort
	}

	switch result := sent[2]; result {
	case 0:
		return nil
	case resultUnknownFunction, resultNoPhy, resultNoIndex, resultPhyVacant, resultUnknownSource, resultInvalidField:
		return fmt.Errorf("%w: result %#02x", ErrNone, result)
	default:
		return fmt.Errorf("the expander refused question %#02x with result %#02x", sent[1], result)
	}
}

// answer checks a frame is the answer to that question and that the expander took it.
func answer(function byte, sent []byte, least int) error {
	if len(sent) < 4 {
		return ErrShort
	}
	if sent[0] != frameResponse || sent[1] != function {
		return fmt.Errorf("the expander answered question %#02x with frame %#02x/%#02x", function, sent[0], sent[1])
	}
	if err := Result(sent); err != nil {
		return err
	}

	if len(sent) < least {
		return ErrShort
	}

	return nil
}

// The kinds of value a phy event is.
const (
	// Counted is a count since the phy was last reset.
	Counted = "count"
	// PeakCount is the most of something seen at once, and PeakSeconds the longest something took.
	PeakCount   = "peak"
	PeakSeconds = "peak_seconds"
)

// Event is one thing an expander counts on a phy, by its name, and its value, which is of the kind Kind says.
type Event struct {
	Name  string
	Kind  string
	Value float64
}

// events is the name of each thing a phy can count, by the number the standard gives it.
var events = map[byte]string{
	0x01: "invalid_dword", 0x02: "running_disparity", 0x03: "loss_of_dword_sync", 0x04: "phy_reset_problem", 0x05: "elasticity_buffer_overflow",
	0x06: "received_error", 0x07: "invalid_spl_packet", 0x08: "loss_of_spl_packet_sync",
	0x20: "received_address_frame_error", 0x21: "sent_abandon_open_reject", 0x22: "received_abandon_open_reject", 0x23: "sent_retry_open_reject",
	0x24: "received_retry_open_reject", 0x25: "received_aip_waiting_on_partial", 0x26: "received_aip_waiting_on_connection", 0x27: "sent_break",
	0x28: "received_break", 0x29: "break_timeout", 0x2a: "connection", 0x2f: "persistent_connection",
	0x40: "sent_ssp_frame", 0x41: "received_ssp_frame", 0x42: "sent_ssp_frame_error", 0x43: "received_ssp_frame_error", 0x44: "sent_credit_blocked",
	0x45: "received_credit_blocked", 0x50: "sent_sata_frame", 0x51: "received_sata_frame", 0x52: "sata_flow_control_overflow",
	0x60: "sent_smp_frame", 0x61: "received_smp_frame", 0x63: "received_smp_frame_error",
}

// The peaks a phy can keep, by the number the standard gives each.
const (
	peakBlocked     = 0x2b
	peakWait        = 0x2c
	peakArbitration = 0x2d
	peakConnection  = 0x2e
)

// ReadPhyEvents reads what an expander counts on one phy, and which phy it is. A phy with nothing set up to count is ErrNone: an expander counts
// nothing until told what to, and telling it is a change this does not make.
func ReadPhyEvents(sent []byte) (phy int, out []Event, err error) {
	if err := answer(functionPhyEvent, sent, 16); err != nil {
		return 0, nil, err
	}

	// an early expander gives each event's length as 0, and they are twelve bytes long
	length := max(int(sent[14])*4, 12)
	at := 16
	for range int(sent[15]) {
		if at+12 > len(sent) {
			break
		}

		source, value := sent[at+3], binary.BigEndian.Uint32(sent[at+4:])
		at += length

		switch source {
		case 0:
			continue
		case peakBlocked:
			out = append(out, Event{Name: "blocked_pathways", Kind: PeakCount, Value: float64(value & 0xff)})
		case peakWait:
			out = append(out, Event{Name: "arbitration_wait", Kind: PeakSeconds, Value: waited(value)})
		case peakArbitration:
			out = append(out, Event{Name: "arbitration", Kind: PeakSeconds, Value: float64(value) / 1e6})
		case peakConnection:
			out = append(out, Event{Name: "connection", Kind: PeakSeconds, Value: float64(value) / 1e6})
		default:
			name, known := events[source]
			if !known {
				name = fmt.Sprintf("source_%02x", source)
			}

			out = append(out, Event{Name: name, Kind: Counted, Value: float64(value)})
		}
	}

	if out == nil {
		return int(sent[9]), nil, fmt.Errorf("%w: nothing is set up to be counted on phy %d", ErrNone, sent[9])
	}

	return int(sent[9]), out, nil
}

// waited is how long a phy waited to be let send, in seconds: in millionths of a second up to 32767, and past that in thousandths, from 33.
func waited(value uint32) float64 {
	if u := value & 0xffff; u >= 0x8000 {
		return float64(33+u-0x8000) / 1000
	}

	return float64(value&0xffff) / 1e6
}

// faults is the name of each fault an expander records in finding what is wired to it, by the number the standard gives it.
var faults = map[byte]string{
	0x01: "error", 0x02: "connecting", 0x03: "route_table_full", 0x04: "out_of_resources", 0x20: "phy_error", 0x21: "lost_dword_sync",
	0x40: "link_error", 0x41: "open_timeout", 0x42: "abandon_open_reject", 0x43: "retry_open_rejects", 0x44: "nexus_loss", 0x45: "break_received",
	0x46: "crc_error", 0x60: "port_error", 0x61: "response_timeout", 0x80: "transport_error", 0xa0: "management_error",
	0xa1: "response_too_short", 0xa2: "response_invalid", 0xa3: "response_inconsistent", 0xa4: "configuring", 0xa5: "self_configuring",
	0xa6: "zone_configuring",
}

// SelfConfigFaults is the faults an expander has recorded in finding what is wired to it: how many it holds, and what the latest was, which is
// empty when it holds none or did not send it.
type SelfConfigFaults struct {
	Recorded int
	Latest   string
}

// ReadSelfConfig reads the faults an expander has recorded in finding what is wired to it.
func ReadSelfConfig(sent []byte) (SelfConfigFaults, error) {
	if err := answer(functionSelfConfig, sent, 20); err != nil {
		return SelfConfigFaults{}, err
	}

	f := SelfConfigFaults{Recorded: int(binary.BigEndian.Uint16(sent[8:]))}
	first, latest := int(binary.BigEndian.Uint16(sent[6:])), int(binary.BigEndian.Uint16(sent[10:]))

	// the length is in units of four bytes, though an early expander gives it in bytes
	length := int(sent[12]) * 4
	if sent[12] == 16 {
		length = 16
	}
	if length < 16 {
		return f, nil
	}

	for k := range int(sent[19]) {
		at := 20 + k*length
		if at+16 > len(sent) {
			break
		}

		if first+k == latest {
			f.Latest = faults[sent[at]]
			if f.Latest == "" {
				f.Latest = fmt.Sprintf("status_%02x", sent[at])
			}
		}
	}

	return f, nil
}

// The kinds of notice of change an expander sends, by the number the standard gives each, and those asked about.
const (
	BroadcastChange       = 0x0
	BroadcastSES          = 0x3
	BroadcastExpander     = 0x4
	BroadcastAsynchronous = 0x5
	BroadcastZone         = 0x8
)

// BroadcastKinds is the kinds of notice asked about, each one question of the expander.
var BroadcastKinds = []byte{BroadcastChange, BroadcastSES, BroadcastExpander, BroadcastAsynchronous, BroadcastZone}

// broadcastNames is what each kind of notice is called.
var broadcastNames = map[byte]string{BroadcastChange: "change", 1: "reserved_change_0", 2: "reserved_change_1", BroadcastSES: "ses", BroadcastExpander: "expander", BroadcastAsynchronous: "asynchronous_event", 6: "reserved_3", 7: "reserved_4", BroadcastZone: "zone_activate"}

// Broadcast is how many notices of one kind an expander has sent from one phy for one reason. Phy is -1 for notices from no phy in particular.
type Broadcast struct {
	Kind   string
	Phy    int
	Reason int
	Count  int
}

// ReadBroadcasts reads how many notices of change an expander has sent.
func ReadBroadcasts(sent []byte) ([]Broadcast, error) {
	if err := answer(functionBroadcast, sent, 12); err != nil {
		return nil, err
	}

	length := int(sent[10]) * 4
	if length < 8 {
		return nil, nil
	}

	var out []Broadcast
	for k := range int(sent[11]) {
		at := 12 + k*length
		if at+8 > len(sent) {
			break
		}

		b := Broadcast{Kind: broadcastNames[sent[at]&0x0f], Phy: int(sent[at+1]), Reason: int(sent[at+2] & 0x0f), Count: int(binary.BigEndian.Uint16(sent[at+4:]))}
		if sent[at+1] == 0xff {
			b.Phy = -1
		}

		out = append(out, b)
	}

	return out, nil
}
