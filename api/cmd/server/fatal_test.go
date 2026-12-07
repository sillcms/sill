package main

import (
	"context"
	"errors"
	"testing"
)

func TestFatalFlushesLogsBeforeExit(t *testing.T) {
	var calls []string
	prevShutdown, prevExit := shutdownLogs, exit
	t.Cleanup(func() { shutdownLogs, exit = prevShutdown, prevExit })
	shutdownLogs = func(context.Context) error { calls = append(calls, "flush"); return nil }
	exit = func(code int) { calls = append(calls, "exit"); panic(code) }

	defer func() {
		if recover() == nil {
			t.Fatal("fatal returned without exiting")
		}
		if len(calls) != 2 || calls[0] != "flush" || calls[1] != "exit" {
			t.Fatalf("calls = %v, want flush then exit", calls)
		}
	}()
	fatal("database", errors.New("unreachable"))
}
