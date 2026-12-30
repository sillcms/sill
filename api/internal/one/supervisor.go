package one

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Part is one program the supervisor owns. Env is the process's complete
// environment when set; nil inherits the supervisor's. Ready, when set, must
// return before the next part starts.
type Part struct {
	Name string
	Path string
	Args []string
	Env  []string
	Dir  string

	Ready func(context.Context) error
	// ReadyTimeout bounds readiness. Zero waits until the context ends or the
	// process exits.
	ReadyTimeout time.Duration
	StopSignal   os.Signal
	// ShutdownReserve is the part of the shared shutdown deadline kept for
	// this part while the parts that started after it stop first.
	ShutdownReserve time.Duration
}

// Supervisor starts parts in order and stops them in reverse order.
type Supervisor struct {
	Parts           []Part
	ShutdownTimeout time.Duration
	Stdout          io.Writer
	Stderr          io.Writer

	readyLogInterval time.Duration
}

type runningPart struct {
	part   Part
	cmd    *exec.Cmd
	done   chan struct{}
	result *processResult
}

type processResult struct {
	err error
}

type exitEvent struct {
	index int
	err   error
}

// Run starts every part, waits for the context or the first part to end, and
// returns the ended part's exit code. A clean stop after the context ends is 0.
func (s *Supervisor) Run(ctx context.Context) int {
	if len(s.Parts) == 0 {
		return 1
	}
	events := make(chan exitEvent, len(s.Parts))
	running := make([]runningPart, 0, len(s.Parts))
	for i, part := range s.Parts {
		cmd := exec.Command(part.Path, part.Args...)
		cmd.Dir = part.Dir
		if len(part.Env) > 0 {
			cmd.Env = part.Env
		}
		cmd.Stdout = s.Stdout
		cmd.Stderr = s.Stderr
		if err := cmd.Start(); err != nil {
			s.stopAll(running)
			return 1
		}
		r := runningPart{part: part, cmd: cmd, done: make(chan struct{}), result: &processResult{}}
		index := i
		go func() {
			err := cmd.Wait()
			r.result.err = err
			events <- exitEvent{index: index, err: err}
			close(r.done)
		}()
		running = append(running, r)
		if part.Ready != nil {
			var readyCtx context.Context
			var cancel context.CancelFunc
			if part.ReadyTimeout > 0 {
				readyCtx, cancel = context.WithTimeout(ctx, part.ReadyTimeout)
			} else {
				readyCtx, cancel = context.WithCancel(ctx)
			}
			ready := make(chan error, 1)
			go func() {
				ready <- part.Ready(readyCtx)
			}()
			logInterval := s.readyLogInterval
			if logInterval <= 0 {
				logInterval = 10 * time.Second
			}
			ticker := time.NewTicker(logInterval)
		waiting:
			for {
				select {
				case err := <-ready:
					cancel()
					ticker.Stop()
					if err != nil {
						select {
						case event := <-events:
							s.stopAll(running)
							return processExitCode(event.err)
						default:
						}
						if ctx.Err() != nil {
							if !s.stopAll(running) {
								return 1
							}
							return 0
						}
						s.stopAll(running)
						return 1
					}
					break waiting
				case event := <-events:
					cancel()
					ticker.Stop()
					s.stopAll(running)
					return processExitCode(event.err)
				case <-ticker.C:
					stderr := s.Stderr
					if stderr == nil {
						stderr = io.Discard
					}
					_, _ = fmt.Fprintf(stderr, "sill-one: waiting for %s to become ready\n", part.Name)
				}
			}
		}
	}

	exited := map[int]bool{}
	code := 0
	select {
	case <-ctx.Done():
	case event := <-events:
		exited[event.index] = true
		code = processExitCode(event.err)
	}
	if !s.stopAllExcept(running, exited) {
		if code == 0 {
			code = 1
		}
	}
	return code
}

func (s *Supervisor) stopAll(running []runningPart) bool {
	return s.stopAllExcept(running, nil)
}

func (s *Supervisor) stopAllExcept(running []runningPart, exited map[int]bool) bool {
	if len(running) == 0 {
		return true
	}
	limit := s.ShutdownTimeout
	if limit == 0 {
		limit = 8 * time.Second
	}
	deadline := time.Now().Add(limit)
	clean := true
	for i := len(running) - 1; i >= 0; i-- {
		if exited != nil && exited[i] {
			continue
		}
		r := running[i]
		select {
		case <-r.done:
			continue
		default:
		}
		signal := r.part.StopSignal
		if signal == nil {
			signal = syscall.SIGTERM
		}
		_ = r.cmd.Process.Signal(signal)
		wait := time.Until(deadline) - shutdownReserveAfter(running[:i], exited)
		if wait < 0 {
			wait = 0
		}
		select {
		case <-r.done:
		case <-time.After(wait):
			clean = false
			_ = r.cmd.Process.Kill()
			<-r.done
		}
	}
	return clean
}

func processExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code := exitErr.ExitCode(); code >= 0 {
			return code
		}
	}
	return 1
}

func mergeEnv(base, overrides []string) []string {
	keys := map[string]bool{}
	for _, kv := range overrides {
		key, _, _ := strings.Cut(kv, "=")
		keys[key] = true
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if !keys[key] {
			out = append(out, kv)
		}
	}
	return append(out, overrides...)
}

func shutdownReserveAfter(parts []runningPart, exited map[int]bool) time.Duration {
	reserve := time.Duration(0)
	for i, r := range parts {
		if exited != nil && exited[i] {
			continue
		}
		select {
		case <-r.done:
			continue
		default:
		}
		reserve += r.part.ShutdownReserve
	}
	return reserve
}
