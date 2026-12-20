//go:build linux

package devices

import (
	"testing"
	"unsafe"
)

// An expander's request is handed to the kernel as bytes, so where each field sits is the kernel's to say: these are the offsets of its own
// sg_io_v4, which are the same on every machine, as every number of eight bytes in it falls on a multiple of eight.
func TestTheExpandersRequestIsLaidOutAsTheKernelExpects(t *testing.T) {
	t.Parallel()

	var r bsgRequest
	for _, field := range []struct {
		name     string
		at, want uintptr
	}{
		{"the request", unsafe.Sizeof(r), 160},
		{"request", unsafe.Offsetof(r.request), 16},
		{"max_response_len", unsafe.Offsetof(r.maxResponseLength), 44},
		{"response", unsafe.Offsetof(r.response), 48},
		{"dout_xfer_len", unsafe.Offsetof(r.outLength), 60},
		{"din_xfer_len", unsafe.Offsetof(r.inLength), 68},
		{"dout_xferp", unsafe.Offsetof(r.out), 72},
		{"din_xferp", unsafe.Offsetof(r.in), 80},
		{"timeout", unsafe.Offsetof(r.timeout), 88},
		{"usr_ptr", unsafe.Offsetof(r.user), 96},
		{"driver_status", unsafe.Offsetof(r.driverStatus), 108},
		{"device_status", unsafe.Offsetof(r.deviceStatus), 116},
		{"din_resid", unsafe.Offsetof(r.inResidual), 136},
		{"generated_tag", unsafe.Offsetof(r.generatedTag), 144},
	} {
		if field.at != field.want {
			t.Errorf("%s is at %d, want %d", field.name, field.at, field.want)
		}
	}
}
