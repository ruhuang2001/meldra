package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type synchronizedWriter struct {
	mu        sync.Mutex
	writer    io.Writer
	terminal  *os.File
	ctx       context.Context
	deadline  interface{ SetWriteDeadline(time.Time) error }
	err       error
	fatal     error
	pending   []byte
	live      bool
	closeOnce sync.Once
	cleanup   func() error
}

const resumedOutputNotice = "\n[Output resumed after a stall; some display output was skipped.]\n"

func (w *synchronizedWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fatal != nil {
		return 0, w.fatal
	}
	if w.ctx != nil && w.ctx.Err() != nil {
		w.recordError(w.ctx.Err())
		return 0, w.fatal
	}
	if w.deadline != nil {
		deadline := time.Now().Add(time.Second)
		if w.ctx != nil {
			if end, ok := w.ctx.Deadline(); ok && end.Before(deadline) {
				deadline = end
			}
		}
		if err := w.deadline.SetWriteDeadline(deadline); err != nil {
			w.recordError(err)
			return 0, err
		}
		if w.ctx != nil {
			cancelled := make(chan struct{})
			stop := context.AfterFunc(w.ctx, func() { _ = w.deadline.SetWriteDeadline(time.Now()); close(cancelled) })
			defer func() {
				if !stop() {
					<-cancelled
				}
				_ = w.deadline.SetWriteDeadline(time.Time{})
			}()
		} else {
			defer w.deadline.SetWriteDeadline(time.Time{})
		}
	}
	if len(w.pending) != 0 {
		n, err := w.writer.Write(w.pending)
		w.pending = w.pending[n:]
		if err == nil && len(w.pending) != 0 {
			err = io.ErrShortWrite
		}
		if err != nil {
			w.recordError(err)
			return 0, err
		}
	}
	n, err := w.writer.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.recordError(err)
		if errors.Is(err, os.ErrDeadlineExceeded) && w.fatal == nil {
			w.pending = []byte(resumedOutputNotice)
		}
	}
	return n, err
}

func (w *synchronizedWriter) recordError(err error) {
	hadError := w.err != nil
	if !hadError {
		w.err = err
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) || w.ctx != nil && w.ctx.Err() != nil {
		if w.fatal == nil {
			w.fatal = err
			if hadError {
				w.err = errors.Join(w.err, err)
			}
		}
	}
}

func (w *synchronizedWriter) Err() error { w.mu.Lock(); defer w.mu.Unlock(); return w.err }

func (w *synchronizedWriter) Fd() uintptr {
	file := w.terminal
	if file == nil {
		file, _ = w.writer.(*os.File)
	}
	if file == nil {
		return ^uintptr(0)
	}
	connection, err := file.SyscallConn()
	if err != nil {
		return ^uintptr(0)
	}
	fd := ^uintptr(0)
	if err := connection.Control(func(value uintptr) { fd = value }); err != nil {
		return ^uintptr(0)
	}
	return fd
}

func (w *synchronizedWriter) Read([]byte) (int, error) { return 0, os.ErrPermission }

func (w *synchronizedWriter) Close() error {
	w.closeOnce.Do(func() {
		if w.cleanup != nil {
			if err := w.cleanup(); err != nil {
				w.mu.Lock()
				w.recordError(err)
				w.mu.Unlock()
			}
		}
	})
	return w.Err()
}

func newSynchronizedWriter(ctx context.Context, output io.Writer) (*synchronizedWriter, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	w := &synchronizedWriter{writer: output, ctx: ctx, live: output == io.Discard}
	w.terminal, _ = output.(*os.File)
	bounded, cleanup, err := deadlineOutput(output)
	if err != nil {
		return nil, nil, err
	}
	if bounded != nil {
		w.writer = bounded
		w.deadline = bounded
		w.live = true
	}
	w.cleanup = cleanup
	return w, func() { _ = w.Close() }, nil
}

func (w *synchronizedWriter) writeLive(ctx context.Context, data []byte) (int, error) {
	if !w.live {
		return 0, errors.New("live output requires a bounded writer")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return w.Write(data)
}

type inputLine struct {
	text string
	err  error
}
type lineController struct {
	errMu   sync.Mutex
	readErr error
	ctx     context.Context
	cancel  context.CancelFunc
	input   *mcpCLIInput
	lines   chan inputLine
	done    chan struct{}
	human   atomic.Bool
	agent   *Agent
	output  io.Writer
}

func newLineController(ctx context.Context, input *mcpCLIInput, agent *Agent, output io.Writer) *lineController {
	ctx, cancel := context.WithCancel(ctx)
	l := &lineController{ctx: ctx, cancel: cancel, input: input, agent: agent, output: output, lines: make(chan inputLine, 32), done: make(chan struct{})}
	go l.read()
	return l
}

func (l *lineController) read() {
	defer close(l.done)
	defer close(l.lines)
	var checks chan func()
	if l.agent.hooks.has(hookEventUserPromptSubmit) {
		checks = make(chan func(), 32)
		var worker sync.WaitGroup
		worker.Go(func() {
			for check := range checks {
				check()
			}
		})
		defer worker.Wait()
		defer close(checks)
	}
	for {
		line, err := l.input.ReadString('\n')
		if err != nil && err != io.EOF && l.ctx.Err() == nil {
			l.errMu.Lock()
			l.readErr = err
			l.errMu.Unlock()
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line != "" && !l.human.Load() {
			if kind, text, ok := parseControlText(line); ok {
				check, controlErr := l.agent.prepareControl(kind, text)
				if !errors.Is(controlErr, ErrNoActiveTurn) {
					if check != nil {
						checks <- func() { l.reportControl(kind, line, check()) }
					} else {
						l.reportControl(kind, line, controlErr)
					}
					if err != nil {
						return
					}
					continue
				}
			}
		}
		select {
		case l.lines <- inputLine{line, err}:
		case <-l.ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

func (l *lineController) reportControl(kind, line string, err error) {
	if err != nil {
		fmt.Fprintln(l.output, "Control failed:", sanitizeTerminalText(err.Error()), "\nUnsubmitted input:", sanitizeTerminalText(line))
	} else {
		fmt.Fprintln(l.output, map[string]string{"steer": "Steering received", "queue": "Queued", "stop": "Stop requested", "mode": "Mode change requested"}[kind])
	}
}

func (l *lineController) next(ctx context.Context) (string, bool) {
	select {
	case line, ok := <-l.lines:
		return line.text, ok && (line.err == nil || line.err == io.EOF && line.text != "")
	case <-ctx.Done():
		return "", false
	}
}

func (l *lineController) humanInput(ctx context.Context, prompt string) (string, bool) {
	l.human.Store(true)
	defer l.human.Store(false)
	fmt.Fprintln(l.output, sanitizeTerminalText(prompt))
	return l.next(ctx)
}

func (l *lineController) close() {
	l.cancel()
	if l.input.interrupt != nil {
		l.input.interrupt.Cancel()
		<-l.done
	}
}

func (l *lineController) approve(ctx context.Context, request ApprovalRequest) bool {
	prompt := request.Prompt
	if prompt == "" {
		prompt = "Approve? [y/N]"
	}
	fmt.Fprintln(l.output, sanitizeTerminalText(request.Title+"\n"+request.Detail+"\n"+prompt))
	text, ok := l.next(ctx)
	return ok && (strings.EqualFold(strings.TrimSpace(text), "y") || strings.EqualFold(strings.TrimSpace(text), "yes"))
}

func (l *lineController) inputError() error { l.errMu.Lock(); defer l.errMu.Unlock(); return l.readErr }
