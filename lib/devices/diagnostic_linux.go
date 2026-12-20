//go:build linux

package devices

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

// The kernel's generic SCSI interface: one request to send a command and wait for its answer.
const (
	sgIO = 0x2285
	// sgInterface marks the request as being in the form used here, and sgFromDevice says the command brings data back.
	sgInterface  = 'S'
	sgFromDevice = -3
	// sgTimeout is how long an enclosure or a disk is given, in thousandths of a second: as long as the kernel's own drivers give one.
	sgTimeout = 30000
	senseSize = 32
)

// sgRequest is the kernel's sg_io_hdr, field for field.
type sgRequest struct {
	interfaceID   int32
	direction     int32
	commandLength uint8
	senseMaximum  uint8
	vectors       uint16
	dataLength    uint32
	data          unsafe.Pointer
	command       unsafe.Pointer
	sense         unsafe.Pointer
	timeout       uint32
	flags         uint32
	packID        int32
	user          unsafe.Pointer
	status        uint8
	maskedStatus  uint8
	messageStatus uint8
	senseWritten  uint8
	hostStatus    uint16
	driverStatus  uint16
	residual      int32
	duration      uint32
	info          uint32
}

// Diagnostic is one page of an enclosure's diagnostics, asked of the SCSI device of that name: sg26. The device is opened for reading only, and
// the kernel then lets nothing through it but commands that read.
func (d Dir) Diagnostic(ctx context.Context, device string, page byte) ([]byte, error) {
	command, data := diagnosticCommand(page), make([]byte, allocation)

	filled, err := d.read(ctx, device, command[:], data)
	if err != nil {
		return nil, fmt.Errorf("page %#02x: %w", page, err)
	}

	return diagnosticPage(page, data[:filled])
}

// Sense is what a disk says when asked how it is, asked of the SCSI device of that name: sg7. It is opened and asked as an enclosure is, and the
// disk answers without spinning up.
func (d Dir) Sense(ctx context.Context, device string) ([]byte, error) {
	command, data := senseCommand(), make([]byte, senseAllocation)

	filled, err := d.read(ctx, device, command[:], data)
	if err != nil {
		return nil, err
	}

	return data[:filled], nil
}

// Command asks the SCSI device of that name one question that only reads, leaving room for an answer that long, and gives back the answer. Any
// command that might change something is refused before anything is opened.
func (d Dir) Command(ctx context.Context, device string, command []byte, room int) ([]byte, error) {
	if err := asking(command, room); err != nil {
		return nil, err
	}

	data := make([]byte, room)
	filled, err := d.read(ctx, device, command, data)
	if err != nil {
		return nil, fmt.Errorf("command %#02x: %w", command[0], err)
	}

	return data[:filled], nil
}

// read sends one command that only reads to the device of that name, and says how much of data the answer filled.
func (d Dir) read(ctx context.Context, device string, command, data []byte) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if !plain(device) {
		return 0, fmt.Errorf("%q is not the name of a device", device)
	}

	path := filepath.Join(string(d), device)
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return 0, fmt.Errorf("opening %s: %w", path, err)
	}
	defer func() { _ = syscall.Close(fd) }()

	sense := make([]byte, senseSize)
	request := sgRequest{interfaceID: sgInterface, direction: sgFromDevice, commandLength: uint8(len(command)), senseMaximum: senseSize, dataLength: uint32(len(data)), data: unsafe.Pointer(&data[0]), command: unsafe.Pointer(&command[0]), sense: unsafe.Pointer(&sense[0]), timeout: sgTimeout} //nolint:gosec // G103, G115: the kernel's interface takes each of these by address, and a command is a few bytes and its answer under 64 KiB

	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), sgIO, uintptr(unsafe.Pointer(&request))) //nolint:gosec // G103: the kernel's interface takes the request by address
	runtime.KeepAlive(command)
	runtime.KeepAlive(data)
	runtime.KeepAlive(sense)
	if errno != 0 {
		return 0, fmt.Errorf("asking %s: %w", path, errno)
	}

	if request.status != 0 || request.hostStatus != 0 || request.driverStatus&0x0f != 0 {
		refused := &RefusalError{Path: path, Status: request.status, Host: request.hostStatus, Driver: request.driverStatus, Sense: sense[:min(int(request.senseWritten), senseSize)]}
		if !refused.recovered() {
			return 0, refused
		}
	}

	return max(len(data)-int(request.residual), 0), nil
}
