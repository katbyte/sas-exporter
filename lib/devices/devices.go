// Package devices asks the hardware itself for what the kernel does not keep in /sys: an enclosure for the pages that describe what is in it, a
// card for the pages its own temperatures are in, a disk for how it is and for pages of what it says of itself, and an expander for what it
// counts. Each means opening a device file, which takes leave an ordinary user does not have, and each only ever reads.
//
// It is the one part of sas-exporter that can only be run for real on a machine with the hardware in it.
package devices

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/katbyte/sas-exporter/lib/scsi"
	"github.com/katbyte/sas-exporter/lib/sense"
	"github.com/katbyte/sas-exporter/lib/smp"
)

// Dir is the directory the machine's device files are in: /dev.
type Dir string

// The SCSI command that asks an enclosure for one page of its diagnostics, RECEIVE DIAGNOSTIC RESULTS, and the most it can be asked to send back.
const (
	receiveDiagnostic = 0x1c
	// pageCodeValid says the command names the page it wants.
	pageCodeValid = 0x01
	// allocation is how much room the enclosure is told there is: the most the command can say, less a little to keep it a multiple of four.
	allocation = 0xfffc
	// diagnosticHeader is the bytes every page starts with, the last two of which say how long the rest is.
	diagnosticHeader = 4
)

// diagnosticCommand is the six bytes that ask for one page.
func diagnosticCommand(page byte) [6]byte {
	return [6]byte{receiveDiagnostic, pageCodeValid, page, allocation >> 8, allocation & 0xff, 0}
}

// diagnosticPage is the page in what an enclosure sent back: as much as the page says it is long, and no more than arrived.
func diagnosticPage(page byte, sent []byte) ([]byte, error) {
	if len(sent) < diagnosticHeader {
		return nil, fmt.Errorf("the enclosure sent %d bytes for page %#02x, too few to be a page", len(sent), page)
	}

	if length := diagnosticHeader + int(binary.BigEndian.Uint16(sent[2:])); length < len(sent) {
		sent = sent[:length]
	}

	return sent, nil
}

// The SCSI command that asks a disk how it is, REQUEST SENSE, and the most it can be asked to send back.
const (
	requestSense    = 0x03
	senseAllocation = 252
)

// senseCommand is the six bytes that ask a disk how it is, with the answer wanted in the older of its two layouts.
func senseCommand() [6]byte {
	return [6]byte{requestSense, 0, 0, 0, senseAllocation, 0}
}

// reading is the SCSI commands sent, every one of which only reads: a page of an enclosure's diagnostics, how a disk is, and a page of what a disk
// says of itself, of its settings or of what it has counted, and how many bad blocks it has.
var reading = map[byte]bool{receiveDiagnostic: true, requestSense: true, scsi.Inquiry: true, scsi.ModeSense: true, scsi.LogSense: true, scsi.ReadDefects: true}

// mostAnswer is the most room an answer is given.
const mostAnswer = 0xfffc

// asking checks a command is one that only reads and leaves room for an answer.
func asking(command []byte, room int) error {
	if len(command) == 0 || !reading[command[0]] {
		return fmt.Errorf("% x is not a command that only reads", command)
	}
	if room <= 0 || room > mostAnswer {
		return fmt.Errorf("%d bytes is no room for an answer", room)
	}

	return nil
}

// askingExpander checks a question for an expander is one that only reads.
func askingExpander(question []byte) error {
	if len(question) < 4 || question[1] >= smp.Reporting {
		return fmt.Errorf("% x is not a question that only reads", question)
	}

	return nil
}

// ErrNoSuch is a device that says it has no such page or does not know the command. It says so at once, and asking again will not change that.
var ErrNoSuch = errors.New("the device has no such page or command")

// The kinds of answer a refusal can be, as the standard numbers them.
const (
	statusCheck       = 0x02
	keyRecovered      = 0x1
	keyIllegalRequest = 0x5
)

// RefusalError is a device that answered a command with something other than success: the kernel's words for how it went, and what the device said of
// why.
type RefusalError struct {
	Path   string
	Status uint8
	Host   uint16
	Driver uint16
	Sense  []byte
}

func (r *RefusalError) Error() string {
	return fmt.Sprintf("%s refused: status %#02x, host %#02x, driver %#02x, sense % x", r.Path, r.Status, r.Host, r.Driver, r.Sense)
}

// Is says a refusal is a device with no such page or command, which it says by calling the command one it cannot take.
func (r *RefusalError) Is(target error) bool {
	return target == ErrNoSuch && r.Status == statusCheck && r.key() == keyIllegalRequest
}

// recovered says the device did what was asked, and only had to try more than once: the answer is good.
func (r *RefusalError) recovered() bool {
	return r.Status == statusCheck && r.Host == 0 && r.key() == keyRecovered
}

// key is the kind of answer the device gave for why, and one no kind is when it gave none.
func (r *RefusalError) key() byte {
	answer, err := sense.Parse(r.Sense)
	if err != nil {
		return 0xff
	}

	return answer.Key
}

// plain says a name is one file's and nothing more: the name of a device comes from the kernel, and is still never let lead out of the directory.
func plain(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`)
}

// The driver whose cards are asked for their own temperature, and the device file it is asked through.
const (
	cardDriver = "mpt3sas"
	cardDevice = "mpt3ctl"
)
