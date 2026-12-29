package one

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSupervisorStartsInOrderAfterReadinessAndStopsInReverse(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "events")
	postgresReady := filepath.Join(dir, "postgres-ready")
	parts := []Part{
		helperPart(t, "postgres", logPath, helperOptions{readyFile: postgresReady, readyDelay: 100 * time.Millisecond}),
		helperPart(t, "api", logPath, helperOptions{}),
	}
	parts[0].Ready = fileReady(postgresReady)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- (&Supervisor{Parts: parts, ShutdownTimeout: 4 * time.Second}).Run(ctx)
	}()
	waitForFile(t, filepath.Join(dir, "started-api"))
	cancel()
	code := <-done
	got := strings.TrimSpace(readFile(t, logPath))
	if code != 0 {
		t.Fatalf("Run exit code = %d, want 0; events =\n%s", code, got)
	}

	want := strings.Join([]string{
		"start postgres",
		"ready postgres",
		"start api",
		"stop api",
		"stop postgres",
	}, "\n")
	if got != want {
		t.Fatalf("events =\n%s\nwant:\n%s", got, want)
	}
}

type helperOptions struct {
	readyFile  string
	readyDelay time.Duration
	exitCode   int
}

func helperPart(t *testing.T, name, logPath string, opts helperOptions) Part {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("test executable: %v", err)
	}
	env := []string{
		"ONE_HELPER=1",
		"ONE_HELPER_NAME=" + name,
		"ONE_HELPER_LOG=" + logPath,
		"ONE_HELPER_STARTED=" + filepath.Join(filepath.Dir(logPath), "started-"+name),
		"ONE_HELPER_ENV_DUMP=" + filepath.Join(filepath.Dir(logPath), "env-"+name),
	}
	if opts.readyFile != "" {
		env = append(env, "ONE_HELPER_READY="+opts.readyFile, "ONE_HELPER_READY_DELAY_MS="+strconv.Itoa(int(opts.readyDelay/time.Millisecond)))
	}
	if opts.exitCode != 0 {
		env = append(env, "ONE_HELPER_EXIT="+strconv.Itoa(opts.exitCode))
	}
	return Part{
		Name: name,
		Path: exe,
		Args: []string{"-test.run=TestHelperProcess"},
		Env:  env,
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("ONE_HELPER") != "1" {
		return
	}
	name := os.Getenv("ONE_HELPER_NAME")
	logPath := os.Getenv("ONE_HELPER_LOG")
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	appendHelperLog(logPath, "start "+name)
	if started := os.Getenv("ONE_HELPER_STARTED"); started != "" {
		if err := os.WriteFile(started, []byte("1"), 0o600); err != nil {
			os.Exit(90)
		}
	}
	if ready := os.Getenv("ONE_HELPER_READY"); ready != "" {
		delay := time.Duration(0)
		if raw := os.Getenv("ONE_HELPER_READY_DELAY_MS"); raw != "" {
			ms, err := strconv.Atoi(raw)
			if err != nil {
				os.Exit(91)
			}
			delay = time.Duration(ms) * time.Millisecond
		}
		go func() {
			time.Sleep(delay)
			appendHelperLog(logPath, "ready "+name)
			_ = os.WriteFile(ready, []byte("1"), 0o600)
		}()
	}
	if dump := os.Getenv("ONE_HELPER_ENV_DUMP"); dump != "" {
		_, found := os.LookupEnv("ONE_PARENT_SECRET")
		_ = os.WriteFile(dump, []byte(strconv.FormatBool(found)), 0o600)
	}
	if raw := os.Getenv("ONE_HELPER_EXIT"); raw != "" {
		code, err := strconv.Atoi(raw)
		if err != nil {
			os.Exit(92)
		}
		os.Exit(code)
	}
	<-signals
	appendHelperLog(logPath, "stop "+name)
	os.Exit(0)
}

func appendHelperLog(path, line string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line + "\n")
	_ = f.Close()
}

func fileReady(path string) func(context.Context) error {
	return func(ctx context.Context) error {
		for {
			if _, err := os.Stat(path); err == nil {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s did not appear", path)
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestSupervisorReturnsTheEndedPartExitCode(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "events")
	parts := []Part{
		helperPart(t, "postgres", logPath, helperOptions{exitCode: 7}),
		helperPart(t, "api", logPath, helperOptions{}),
	}
	code := (&Supervisor{Parts: parts, ShutdownTimeout: 2 * time.Second}).Run(context.Background())
	if code != 7 {
		t.Fatalf("Run exit code = %d, want the ended part's 7", code)
	}
}

func TestSupervisorPartEnvironmentDoesNotInheritSecrets(t *testing.T) {
	t.Setenv("ONE_PARENT_SECRET", "secret")
	dir := t.TempDir()
	logPath := filepath.Join(dir, "events")
	parts := []Part{helperPart(t, "postgres", logPath, helperOptions{exitCode: 7})}
	(&Supervisor{Parts: parts, ShutdownTimeout: time.Second}).Run(context.Background())
	if got := strings.TrimSpace(readFile(t, filepath.Join(dir, "env-postgres"))); got != "false" {
		t.Fatalf("parent secret visible in part environment = %s, want false", got)
	}
}

func TestSupervisorReturnsTheExitCodeOfAPartThatEndsDuringReadiness(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "events")
	part := helperPart(t, "postgres", logPath, helperOptions{exitCode: 7})
	part.Ready = fileReady(filepath.Join(dir, "never-ready"))
	part.ReadyTimeout = 500 * time.Millisecond

	start := time.Now()
	code := (&Supervisor{Parts: []Part{part}, ShutdownTimeout: time.Second}).Run(context.Background())
	if code != 7 {
		t.Fatalf("Run exit code = %d, want the ended part's 7", code)
	}
	if elapsed := time.Since(start); elapsed >= 400*time.Millisecond {
		t.Fatalf("Run took %s, want it to stop waiting when the part exits", elapsed)
	}
}
