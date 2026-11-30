// Package sysx runs system commands safely: always a program plus separate
// arguments (never a shell string), a time limit, a predictable environment,
// and a cap on how much output is kept.
package sysx

import (
	"bytes"
	"context"
	"errors"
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

// limitedBuffer keeps the first and the last part of long output: the start
// says what ran, the end how it ended (an error, or a summary such as
// restic's, which comes last after thousands of progress lines).
type limitedBuffer struct {
	head    []byte
	tail    []byte
	dropped int
}

const halfOutput = maxOutput / 2

func (l *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if room := halfOutput - len(l.head); room > 0 {
		take := min(room, len(p))
		l.head = append(l.head, p[:take]...)
		p = p[take:]
	}
	if len(p) == 0 {
		return n, nil
	}
	l.tail = append(l.tail, p...)
	// Trim now and then, not on every write: restic writes thousands of lines.
	if len(l.tail) > 2*halfOutput {
		over := len(l.tail) - halfOutput
		l.dropped += over
		l.tail = append(l.tail[:0:0], l.tail[over:]...)
	}
	return n, nil
}

// String is the kept output, with a note where the middle was left out.
func (l *limitedBuffer) String() string {
	tail, dropped := l.tail, l.dropped
	if over := len(tail) - halfOutput; over > 0 {
		tail, dropped = tail[over:], dropped+over
	}
	if dropped == 0 {
		return string(l.head) + string(tail)
	}
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:] // start the end part at a whole line
	}
	return string(l.head) + fmt.Sprintf("\n[... %d bytes of output left out ...]\n", dropped) + string(tail)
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

// outputWait is how long a finished program's output is still read: a
// daemon it started (lswsctrl starting OpenLiteSpeed, say) inherits the
// output and would otherwise keep it open, and the wait, forever.
var outputWait = 5 * time.Second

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
	cmd.WaitDelay = outputWait
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // it finished well; something it started still holds its output
	}
	r := Result{Cmd: name + " " + strings.Join(args, " "), Output: out.String()}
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
