//go:build windows

package sys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipeRejectRemoteClients = 0x00000008
	pipeWaitSliceMs         = 50
)

var (
	pipeKernel32      = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = pipeKernel32.NewProc("WaitNamedPipeW")
)

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

// ListenNamedPipe creates a Windows Named Pipe listener at pipeName using the
// provided SDDL security descriptor (or default DACL when empty) and buffer
// size. Overlapped I/O waits use synchronous kernel waits rather than hidden
// IOCP completion channels so Go 1.27's goroutineleak profiler never
// misclassifies blocked pipe operations as leaked.
func ListenNamedPipe(pipeName, securityDescriptor string, bufSize uint32) (net.Listener, error) {
	name16, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, fmt.Errorf("sys: encode pipe name %q: %w", pipeName, err)
	}

	var sd *windows.SECURITY_DESCRIPTOR
	if securityDescriptor != "" {
		sd, err = windows.SecurityDescriptorFromString(securityDescriptor)
		if err != nil {
			return nil, fmt.Errorf("sys: parse pipe SDDL for %q: %w", pipeName, err)
		}
	}

	closeEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("sys: create pipe listener close event: %w", err)
	}

	ln := &namedPipeListener{
		name:       pipeName,
		name16:     name16,
		sd:         sd,
		bufSize:    bufSize,
		closeEvent: closeEvent,
	}

	first, err := ln.createInstance(true)
	if err != nil {
		_ = windows.CloseHandle(closeEvent)
		return nil, err
	}

	ln.nextHandle = first

	return ln, nil
}

// DialNamedPipe connects to an existing Windows Named Pipe, retrying while the
// server reports ERROR_PIPE_BUSY until ctx is canceled or expires.
func DialNamedPipe(ctx context.Context, pipeName string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	name16, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, fmt.Errorf("sys: encode pipe name %q: %w", pipeName, err)
	}

	const flags = windows.FILE_FLAG_OVERLAPPED |
		windows.SECURITY_SQOS_PRESENT |
		windows.SECURITY_IDENTIFICATION

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		h, err := windows.CreateFile(
			name16,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			flags,
			0,
		)
		if err == nil {
			return newNamedPipeConn(h, pipeName)
		}

		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}

		waitMs := uint32(pipeWaitSliceMs)

		if deadline, ok := ctx.Deadline(); ok {
			rem := time.Until(deadline)
			if rem <= 0 {
				return nil, context.DeadlineExceeded
			}

			if ms := uint32(rem.Milliseconds()); ms < waitMs {
				waitMs = max(ms, 1)
			}
		}

		if waitErr := waitNamedPipe(name16, waitMs); waitErr != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}

			if errors.Is(waitErr, windows.ERROR_SEM_TIMEOUT) {
				continue
			}

			if errors.Is(waitErr, windows.ERROR_FILE_NOT_FOUND) {
				return nil, waitErr
			}
		}
	}
}

func waitNamedPipe(name16 *uint16, timeoutMs uint32) error {
	r1, _, err := procWaitNamedPipe.Call(uintptr(unsafe.Pointer(name16)), uintptr(timeoutMs))
	if r1 != 0 {
		return nil
	}

	return err
}

type namedPipeListener struct {
	name       string
	name16     *uint16
	sd         *windows.SECURITY_DESCRIPTOR
	bufSize    uint32
	closeEvent windows.Handle

	acceptMu   sync.Mutex
	mu         sync.Mutex
	closed     bool
	nextHandle windows.Handle
	wg         sync.WaitGroup
}

func (l *namedPipeListener) createInstance(first bool) (windows.Handle, error) {
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX | windows.FILE_FLAG_OVERLAPPED)
	if first {
		openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}

	pipeMode := uint32(
		windows.PIPE_TYPE_BYTE |
			windows.PIPE_READMODE_BYTE |
			windows.PIPE_WAIT |
			pipeRejectRemoteClients,
	)

	var sa *windows.SecurityAttributes
	if l.sd != nil {
		sa = &windows.SecurityAttributes{
			Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			SecurityDescriptor: l.sd,
		}
	}

	h, err := windows.CreateNamedPipe(
		l.name16,
		openMode,
		pipeMode,
		windows.PIPE_UNLIMITED_INSTANCES,
		l.bufSize,
		l.bufSize,
		0,
		sa,
	)
	runtime.KeepAlive(l.sd)

	if err != nil {
		return 0, err
	}

	return h, nil
}

func (l *namedPipeListener) Accept() (net.Conn, error) {
	l.acceptMu.Lock()
	defer l.acceptMu.Unlock()

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil, net.ErrClosed
	}

	h := l.nextHandle
	l.nextHandle = 0
	l.wg.Add(1)
	l.mu.Unlock()

	var err error
	if h == 0 {
		h, err = l.createInstance(false)
		if err != nil {
			l.wg.Done()
			return nil, err
		}
	}

	connErr := l.connectInstance(h)
	if connErr != nil {
		_ = windows.CloseHandle(h)
		l.wg.Done()

		return nil, connErr
	}

	// Pre-create the next server instance before returning so concurrent
	// clients see a listening pipe instead of ERROR_FILE_NOT_FOUND.
	l.mu.Lock()
	if !l.closed && l.nextHandle == 0 {
		if nextH, createErr := l.createInstance(false); createErr == nil {
			l.nextHandle = nextH
		}
	}
	l.mu.Unlock()
	l.wg.Done()

	return newNamedPipeConn(h, l.name)
}

func (l *namedPipeListener) connectInstance(h windows.Handle) error {
	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}

	defer func() {
		_ = windows.CloseHandle(ioEvent)
	}()

	var ov windows.Overlapped
	ov.HEvent = ioEvent

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(&ov)

	err = windows.ConnectNamedPipe(h, &ov)
	if err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED) || errors.Is(err, windows.ERROR_NO_DATA) {
		return nil
	}

	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return err
	}

	ev, waitErr := windows.WaitForMultipleObjects(
		[]windows.Handle{ioEvent, l.closeEvent},
		false,
		windows.INFINITE,
	)
	if waitErr != nil {
		_ = windows.CancelIoEx(h, &ov)

		var n uint32
		_ = windows.GetOverlappedResult(h, &ov, &n, true)

		return waitErr
	}

	if ev == windows.WAIT_OBJECT_0+1 {
		_ = windows.CancelIoEx(h, &ov)

		var n uint32
		_ = windows.GetOverlappedResult(h, &ov, &n, true)

		return net.ErrClosed
	}

	var n uint32
	if err := windows.GetOverlappedResult(h, &ov, &n, false); err != nil {
		if errors.Is(err, windows.ERROR_PIPE_CONNECTED) || errors.Is(err, windows.ERROR_NO_DATA) {
			return nil
		}

		return err
	}

	return nil
}

func (l *namedPipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}

	l.closed = true
	pending := l.nextHandle
	l.nextHandle = 0
	l.mu.Unlock()

	_ = windows.SetEvent(l.closeEvent)
	l.wg.Wait()

	if pending != 0 {
		_ = windows.CloseHandle(pending)
	}

	return windows.CloseHandle(l.closeEvent)
}

func (l *namedPipeListener) Addr() net.Addr {
	return pipeAddr(l.name)
}

type namedPipeConn struct {
	h          windows.Handle
	addr       pipeAddr
	closeEvent windows.Handle
	readWake   windows.Handle
	writeWake  windows.Handle

	closeMu sync.Mutex
	closed  atomic.Bool
	ioWG    sync.WaitGroup

	readMu  sync.Mutex
	writeMu sync.Mutex

	deadlineMu    sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time
}

func newNamedPipeConn(h windows.Handle, name string) (*namedPipeConn, error) {
	closeEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}

	readWake, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(closeEvent)
		_ = windows.CloseHandle(h)

		return nil, err
	}

	writeWake, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(readWake)
		_ = windows.CloseHandle(closeEvent)
		_ = windows.CloseHandle(h)

		return nil, err
	}

	return &namedPipeConn{
		h:          h,
		addr:       pipeAddr(name),
		closeEvent: closeEvent,
		readWake:   readWake,
		writeWake:  writeWake,
	}, nil
}

func (c *namedPipeConn) beginIO() bool {
	c.closeMu.Lock()
	defer c.closeMu.Unlock()

	if c.closed.Load() {
		return false
	}

	c.ioWG.Add(1)

	return true
}

func (c *namedPipeConn) Read(b []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if !c.beginIO() {
		return 0, net.ErrClosed
	}
	defer c.ioWG.Done()

	if c.deadlineExpired(true) {
		return 0, os.ErrDeadlineExceeded
	}

	n, err := c.doOverlapped(b, true)
	if errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) {
		if n > 0 {
			return n, nil
		}

		return 0, io.EOF
	}

	return n, err
}

func (c *namedPipeConn) Write(b []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if !c.beginIO() {
		return 0, net.ErrClosed
	}
	defer c.ioWG.Done()

	if c.deadlineExpired(false) {
		return 0, os.ErrDeadlineExceeded
	}

	return c.doOverlapped(b, false)
}

func (c *namedPipeConn) doOverlapped(b []byte, isRead bool) (int, error) {
	ioEvent, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}

	defer func() {
		_ = windows.CloseHandle(ioEvent)
	}()

	var ov windows.Overlapped
	ov.HEvent = ioEvent

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(&ov)

	if len(b) > 0 {
		pinner.Pin(&b[0])
	}

	var done uint32
	if isRead {
		err = windows.ReadFile(c.h, b, &done, &ov)
	} else {
		err = windows.WriteFile(c.h, b, &done, &ov)
	}

	if err == nil {
		return int(done), nil
	}

	if !errors.Is(err, windows.ERROR_IO_PENDING) {
		return int(done), err
	}

	wakeEvent := c.writeWake
	if isRead {
		wakeEvent = c.readWake
	}

	handles := []windows.Handle{ioEvent, c.closeEvent, wakeEvent}

	for {
		waitMs, expired := c.remainingWaitMs(isRead)
		if expired {
			return c.cancelOverlapped(&ov, os.ErrDeadlineExceeded)
		}

		ev, waitErr := windows.WaitForMultipleObjects(handles, false, waitMs)
		if waitErr != nil {
			return c.cancelOverlapped(&ov, waitErr)
		}

		switch ev {
		case windows.WAIT_OBJECT_0:
			var n uint32
			if rErr := windows.GetOverlappedResult(c.h, &ov, &n, false); rErr != nil {
				if errors.Is(rErr, windows.ERROR_OPERATION_ABORTED) && c.closed.Load() {
					return int(n), net.ErrClosed
				}

				return int(n), rErr
			}

			return int(n), nil
		case windows.WAIT_OBJECT_0 + 1:
			return c.cancelOverlapped(&ov, net.ErrClosed)
		case windows.WAIT_OBJECT_0 + 2:
			_ = windows.ResetEvent(wakeEvent)
			continue
		case uint32(windows.WAIT_TIMEOUT):
			return c.cancelOverlapped(&ov, os.ErrDeadlineExceeded)
		default:
			return c.cancelOverlapped(&ov, fmt.Errorf("sys: unexpected pipe wait result %d", ev))
		}
	}
}

func (c *namedPipeConn) cancelOverlapped(ov *windows.Overlapped, fallbackErr error) (int, error) {
	_ = windows.CancelIoEx(c.h, ov)

	var n uint32

	err := windows.GetOverlappedResult(c.h, ov, &n, true)
	if err == nil {
		return int(n), nil
	}

	if errors.Is(err, windows.ERROR_OPERATION_ABORTED) {
		return int(n), fallbackErr
	}

	return int(n), err
}

func (c *namedPipeConn) deadlineExpired(isRead bool) bool {
	c.deadlineMu.Lock()
	defer c.deadlineMu.Unlock()

	d := c.writeDeadline
	if isRead {
		d = c.readDeadline
	}

	return !d.IsZero() && !time.Now().Before(d)
}

func (c *namedPipeConn) remainingWaitMs(isRead bool) (uint32, bool) {
	c.deadlineMu.Lock()

	d := c.writeDeadline
	if isRead {
		d = c.readDeadline
	}

	c.deadlineMu.Unlock()

	if d.IsZero() {
		return windows.INFINITE, false
	}

	rem := time.Until(d)
	if rem <= 0 {
		return 0, true
	}

	ms := rem.Milliseconds()
	if ms >= int64(windows.INFINITE) {
		return windows.INFINITE - 1, false
	}

	return max(uint32(ms), 1), false
}

func (c *namedPipeConn) Close() error {
	c.closeMu.Lock()
	if c.closed.Load() {
		c.closeMu.Unlock()
		return nil
	}

	c.closed.Store(true)
	c.closeMu.Unlock()

	_ = windows.SetEvent(c.closeEvent)
	_ = windows.CancelIoEx(c.h, nil)
	c.ioWG.Wait()

	err := windows.CloseHandle(c.h)
	_ = windows.CloseHandle(c.closeEvent)
	_ = windows.CloseHandle(c.readWake)
	_ = windows.CloseHandle(c.writeWake)

	return err
}

func (c *namedPipeConn) LocalAddr() net.Addr  { return c.addr }
func (c *namedPipeConn) RemoteAddr() net.Addr { return c.addr }

func (c *namedPipeConn) SetDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	c.deadlineMu.Unlock()

	_ = windows.SetEvent(c.readWake)
	_ = windows.SetEvent(c.writeWake)

	return nil
}

func (c *namedPipeConn) SetReadDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	c.readDeadline = t
	c.deadlineMu.Unlock()

	_ = windows.SetEvent(c.readWake)

	return nil
}

func (c *namedPipeConn) SetWriteDeadline(t time.Time) error {
	c.deadlineMu.Lock()
	c.writeDeadline = t
	c.deadlineMu.Unlock()

	_ = windows.SetEvent(c.writeWake)

	return nil
}
