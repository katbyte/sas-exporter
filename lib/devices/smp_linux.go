//go:build linux

package devices

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"github.com/katbyte/sas-exporter/lib/smp"
)

// The kernel's interface for asking an expander through its card: a request in the newer form, carrying the question out and the answer back.
const (
	bsgDir = "bsg"
	// bsgInterface marks the request as being in that form, and bsgTransport says it is a question for the link rather than a SCSI command.
	bsgInterface = 'Q'
	bsgTransport = 2
	bsgUnused    = 16
)

// bsgRequest is the kernel's sg_io_v4, field for field. The addresses are numbers here, as they are there, so the buffers they point at are kept
// where they are for as long as the request is out.
type bsgRequest struct {
	guard             int32
	protocol          uint32
	subprotocol       uint32
	requestLength     uint32
	request           uint64
	requestTag        uint64
	requestAttribute  uint32
	requestPriority   uint32
	requestExtra      uint32
	maxResponseLength uint32
	response          uint64
	outVectors        uint32
	outLength         uint32
	inVectors         uint32
	inLength          uint32
	out               uint64
	in                uint64
	timeout           uint32
	flags             uint32
	user              uint64
	spareIn           uint32
	driverStatus      uint32
	transportStatus   uint32
	deviceStatus      uint32
	retryDelay        uint32
	info              uint32
	duration          uint32
	responseLength    uint32
	inResidual        int32
	outResidual       int32
	generatedTag      uint64
	spareOut          uint32
	padding           uint32
}

// SMP asks the expander of that name one question that only reads, through the device the kernel makes for it: expander-1:0. Any question that
// might change something is refused before anything is opened.
func (d Dir) SMP(ctx context.Context, expander string, question []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := askingExpander(question); err != nil {
		return nil, err
	}
	if !plain(expander) {
		return nil, fmt.Errorf("%q is not the name of an expander", expander)
	}

	path := filepath.Join(string(d), bsgDir, expander)
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	defer func() { _ = syscall.Close(fd) }()

	// the question and the answer each have room for the check at their end, which the card fills in and checks
	unused, answer := make([]byte, bsgUnused), make([]byte, smp.Answer)
	var pinned runtime.Pinner
	pinned.Pin(&unused[0])
	pinned.Pin(&question[0])
	pinned.Pin(&answer[0])
	defer pinned.Unpin()

	request := bsgRequest{
		guard: bsgInterface, subprotocol: bsgTransport, requestLength: bsgUnused, request: uint64(uintptr(unsafe.Pointer(&unused[0]))), //nolint:gosec // G103: the kernel's interface takes each buffer by address
		outLength: uint32(len(question)), out: uint64(uintptr(unsafe.Pointer(&question[0]))), //nolint:gosec // G103, G115: a question is a few bytes, and the kernel takes it by address
		inLength: uint32(len(answer)), in: uint64(uintptr(unsafe.Pointer(&answer[0]))), //nolint:gosec // G103: the kernel's interface takes each buffer by address
		timeout: sgTimeout,
	}

	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sgIO, uintptr(unsafe.Pointer(&request))) //nolint:gosec // G103: the kernel's interface takes the request by address
	if errno != 0 {
		return nil, fmt.Errorf("asking %s: %w", path, errno)
	}
	if request.driverStatus != 0 || request.transportStatus != 0 || request.deviceStatus != 0 {
		return nil, fmt.Errorf("%s refused: driver %#02x, transport %#02x, device %#02x", path, request.driverStatus, request.transportStatus, request.deviceStatus)
	}

	return answer[:max(len(answer)-int(request.inResidual), 0)], nil
}
