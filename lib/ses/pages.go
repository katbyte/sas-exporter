package ses

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
)

// The pages an enclosure may have beside those that describe what it holds.
const (
	// PageSupported lists the pages the enclosure has. Every enclosure has it.
	PageSupported byte = 0x00
	// PageHelp is the enclosure's own words on itself, PageString what its maker has it say, PageFirmware the state of any new firmware being
	// loaded into it, and PageNickname the name it has been given: one of each for the enclosure and for every other it speaks for.
	PageHelp     byte = 0x03
	PageString   byte = 0x04
	PageFirmware byte = 0x0e
	PageNickname byte = 0x0f
)

// Marks is what an enclosure says of a slot beyond its status and its lights, which the kernel does not pass on, each said to be so or not. An
// array slot says more than a plain one. Nil for anything that is not a slot.
func (e *Element) Marks() []Problem {
	if !e.Kind.Slot() {
		return nil
	}

	s := e.Status
	marks := []Problem{
		{"predicted_failure", s[0]&0x40 != 0},
		{"disabled", s[0]&0x20 != 0},
		{"swapped", s[0]&0x10 != 0},
		{"do_not_remove", s[2]&0x40 != 0},
		{"ready_to_insert", s[2]&0x08 != 0},
		{"remove", s[2]&0x04 != 0},
		{"fault_sensed", s[3]&0x40 != 0},
		{"fault_requested", s[3]&0x20 != 0},
		{"device_off", s[3]&0x10 != 0},
		// bypassed by the enclosure, by whoever manages it or by the disk itself, on either of its two ports
		{"bypassed", s[2]&0xb0 != 0 || s[3]&0x8f != 0},
	}

	if e.Kind == KindArrayDeviceSlot {
		marks = append(marks,
			Problem{"ok", s[1]&0x80 != 0},
			Problem{"reserved", s[1]&0x40 != 0},
			Problem{"hot_spare", s[1]&0x20 != 0},
			Problem{"consistency_check", s[1]&0x10 != 0},
			Problem{"in_critical_array", s[1]&0x08 != 0},
			Problem{"in_failed_array", s[1]&0x04 != 0},
			Problem{"rebuilding", s[1]&0x02 != 0},
			Problem{"rebuild_aborted", s[1]&0x01 != 0},
		)
	}

	return marks
}

// Supported is the pages an enclosure has, from its page that lists them.
func Supported(sent []byte) ([]byte, error) {
	if len(sent) < 4 || sent[0] != PageSupported {
		return nil, fmt.Errorf("the enclosure's list of its pages is %d bytes, or not that page", len(sent))
	}

	return sent[4:min(4+int(binary.BigEndian.Uint16(sent[2:])), len(sent))], nil
}

// Text is one thing an enclosure says in words, for one of the enclosures it speaks for: 0 for itself.
type Text struct {
	Subenclosure int
	Text         string
}

// Texts reads the help text or the maker's string out of their page, one for each enclosure that gives one. A string that is not text is given as
// hex, as the enclosure sent it.
func Texts(page byte, sent []byte) ([]Text, error) {
	var out []Text
	err := each(page, sent, func(entry []byte) int {
		length := 4 + int(binary.BigEndian.Uint16(entry[2:]))
		if text := words(entry[4:min(length, len(entry))]); text != "" {
			out = append(out, Text{Subenclosure: int(entry[1]), Text: text})
		}

		return length
	})

	return out, err
}

// Nicknames reads the name each enclosure has been given, and leaves out one given none.
func Nicknames(sent []byte) ([]Text, error) {
	var out []Text
	err := each(PageNickname, sent, func(entry []byte) int {
		if len(entry) >= 40 {
			if name := words(entry[8:40]); name != "" {
				out = append(out, Text{Subenclosure: int(entry[1]), Text: name})
			}
		}

		return 40
	})

	return out, err
}

// Firmware is the state of any new firmware being loaded into one enclosure, in the page's words, and the number the enclosure gave for it.
type Firmware struct {
	Subenclosure int
	Status       string
	Code         byte
}

// firmwareStates is each state of loading new firmware, by the number the standard gives it.
var firmwareStates = map[byte]string{
	0x00: "none", 0x01: "downloading", 0x02: "updating", 0x03: "updating_deferred",
	0x10: "complete", 0x11: "complete_after_reset", 0x12: "complete_after_power_cycle", 0x13: "complete_after_activation",
	0x80: "error", 0x81: "image_error", 0x82: "timeout", 0x83: "internal_error_needs_new_firmware", 0x84: "internal_error_reset_safe",
	0x85: "unexpected_activation",
}

// FirmwareStates reads the state of loading new firmware into each enclosure.
func FirmwareStates(sent []byte) ([]Firmware, error) {
	var out []Firmware
	err := each(PageFirmware, sent, func(entry []byte) int {
		if len(entry) >= 4 {
			status, known := firmwareStates[entry[2]]
			if !known {
				status = fmt.Sprintf("status_%02x", entry[2])
			}

			out = append(out, Firmware{Subenclosure: int(entry[1]), Status: status, Code: entry[2]})
		}

		return 16
	})

	return out, err
}

// each goes through a page that has one entry for the enclosure and one for every other it speaks for: read is handed each, from where it starts,
// and gives back how long it was.
func each(page byte, sent []byte, read func(entry []byte) int) error {
	if len(sent) < pageHeader || sent[0] != page {
		return fmt.Errorf("the enclosure's page %#02x is %d bytes, or not that page", page, len(sent))
	}

	end := min(4+int(binary.BigEndian.Uint16(sent[2:])), len(sent))
	for at, left := pageHeader, int(sent[1])+1; left > 0 && at+4 <= end; left-- {
		at += read(sent[at:end])
	}

	return nil
}

// words is what an enclosure sent as text, less the padding around it, or as hex when it is not text.
func words(sent []byte) string {
	text := strings.Trim(string(sent), " \t\r\n\x00")
	for _, r := range text {
		if r > unicode.MaxASCII || (!unicode.IsPrint(r) && !unicode.IsSpace(r)) {
			return hex.EncodeToString(sent)
		}
	}

	return text
}
