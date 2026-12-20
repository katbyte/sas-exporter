//go:build !linux

package devices

import (
	"context"
	"errors"
	"fmt"
)

// Diagnostic is one page of an enclosure's diagnostics, which only the Linux kernel is asked for.
func (Dir) Diagnostic(context.Context, string, byte) ([]byte, error) {
	return nil, fmt.Errorf("asking an enclosure for its pages: %w", errors.ErrUnsupported)
}

// Sense is what a disk says when asked how it is, which only the Linux kernel is asked for.
func (Dir) Sense(context.Context, string) ([]byte, error) {
	return nil, fmt.Errorf("asking a disk how it is: %w", errors.ErrUnsupported)
}

// Command is a question for a disk, which only the Linux kernel is asked.
func (Dir) Command(context.Context, string, []byte, int) ([]byte, error) {
	return nil, fmt.Errorf("asking a disk: %w", errors.ErrUnsupported)
}

// SMP is a question for an expander, which only the Linux kernel is asked.
func (Dir) SMP(context.Context, string, []byte) ([]byte, error) {
	return nil, fmt.Errorf("asking an expander: %w", errors.ErrUnsupported)
}
