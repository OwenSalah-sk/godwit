package conn

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassifyEOFAndReset(t *testing.T) {
	op := func(op string, errno syscall.Errno) error {
		return &net.OpError{Op: op, Net: "tcp", Err: os.NewSyscallError(op, errno)}
	}
	for _, tc := range []struct {
		name string
		err  error
		want FailureKind
	}{
		{name: "bare EOF", err: io.EOF, want: FailureConnect},
		{name: "wrapped imap connect EOF", err: fmt.Errorf("imap connect imap.example.com:993: %w", io.EOF), want: FailureConnect},
		{name: "bare unexpected EOF", err: io.ErrUnexpectedEOF, want: FailureConnect},
		{name: "wrapped imap connect unexpected EOF", err: fmt.Errorf("imap connect imap.example.com:993: %w", io.ErrUnexpectedEOF), want: FailureConnect},
		{name: "ECONNRESET", err: op("read", syscall.ECONNRESET), want: FailureConnect},
		{name: "wrapped imap connect ECONNRESET", err: fmt.Errorf("imap connect imap.example.com:993: %w", op("read", syscall.ECONNRESET)), want: FailureConnect},
		{name: "WSAECONNRESET", err: op("read", wsaeConnReset), want: FailureConnect},
		{name: "non-connect error stays protocol", err: errors.New("unexpected server response"), want: FailureProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Classify(tc.err))
		})
	}
}
