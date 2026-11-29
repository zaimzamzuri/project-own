// Package sysx runs system commands safely: always a program plus separate
// arguments (never a shell string), a time limit, a predictable environment,
// and a cap on how much output is kept.
package sysx

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

const maxOutput = 64 * 1024

// Result of one command.
type Result struct {
	Cmd    string `json:"cmd"`
	Output string `json:"output"`
	Code   int    `json:"code"`
}

// limitedBuffer keeps the first and last part of long output.
type limitedBuffer struct {
	buf     bytes.Buffer
	dropped int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.buf.Len()+len(p) > maxOutput {
		keep := maxOutput - l.buf.Len()
		if keep > 0 {
			l.buf.Write(p[:keep])
		}
		l.dropped += len(p) - max(keep, 0)
		return len(p), nil
	}
	return l.buf.Write(p)
}

// Run executes name with args and returns its combined output. A non-zero exit
// is returned as an error that includes the last lines of output.
func Run(ctx context.Context, timeout time.Duration, env []string, name string, args ...string) (Result, error) {
	return run(ctx, timeout, env, nil, name, args...)
}

// RunInput is Run with text fed to the program's standard input, for secrets
// such as passwords that mustn't appear on a command line (where any user
// on the server could see them in the process list).
func RunInput(ctx context.Context, timeout time.Duration, input string, name string, args ...string) (Result, error) {
	return run(ctx, timeout, nil, strings.NewReader(input), name, args...)
}

func run(ctx context.Context, timeout time.Duration, env []string, stdin io.Reader, name string, args ...string) (Result, error) {
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append([]string{
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LC_ALL=C.UTF-8",
		"LANG=C.UTF-8",
		"DEBIAN_FRONTEND=noninteractive",
		"HOME=/root",
	}, env...)
	var out limitedBuffer
	if stdin != nil {
		cmd.Stdin = stdin
	}
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	r := Result{Cmd: name + " " + strings.Join(args, " "), Output: out.buf.String()}
	if out.dropped > 0 {
		r.Output += fmt.Sprintf("\n[... %d more bytes of output not kept]", out.dropped)
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			r.Code = ee.ExitCode()
		} else {
			r.Code = -1
		}
		if ctx.Err() == context.DeadlineExceeded {
			return r, fmt.Errorf("%s took longer than %s and was stopped", name, timeout)
		}
		return r, fmt.Errorf("%s failed (exit %d): %s", name, r.Code, Tail(r.Output, 6))
	}
	return r, nil
}

// Tail returns the last n non-empty lines of s.
func Tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, " | ")
}
