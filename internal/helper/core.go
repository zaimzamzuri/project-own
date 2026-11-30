// Package helper is the only part of Project OWN with administrator rights.
// It listens on a local socket that only the panel's own user (and root) can
// reach, and it does nothing but the actions in its fixed list, each of which
// checks every argument before touching the system.
package helper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const SocketPath = "/run/own/helper.sock"

// Request is one call from the panel.
type Request struct {
	Action string          `json:"action"`
	Args   json.RawMessage `json:"args,omitempty"`
}

// Response is the helper's answer.
type Response struct {
	OK     bool            `json:"ok"`
	Error  string          `json:"error,omitempty"`
	Log    string          `json:"log,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

type handler func(ctx context.Context, args json.RawMessage, log *logBuf) (any, error)

var (
	actionsMu sync.Mutex
	actions   = map[string]handler{}
)

func register(name string, h handler) {
	actionsMu.Lock()
	defer actionsMu.Unlock()
	actions[name] = h
}

// Actions lists every action the helper accepts.
func Actions() []string {
	actionsMu.Lock()
	defer actionsMu.Unlock()
	out := make([]string, 0, len(actions))
	for k := range actions {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Dispatch runs one action. Only one changing action runs at a time, so two
// requests can't edit the same config file at once.
var serial sync.Mutex

func Dispatch(ctx context.Context, req Request) Response {
	actionsMu.Lock()
	h, ok := actions[req.Action]
	actionsMu.Unlock()
	if !ok {
		return Response{Error: fmt.Sprintf("the helper doesn't do %q", req.Action)}
	}
	if !strings.HasSuffix(req.Action, ".info") && !strings.HasSuffix(req.Action, ".status") && !strings.HasSuffix(req.Action, ".list") {
		serial.Lock()
		defer serial.Unlock()
	}
	log := &logBuf{}
	res, err := h(ctx, req.Args, log)
	resp := Response{OK: err == nil, Log: log.String()}
	if err != nil {
		resp.Error = err.Error()
	}
	if res != nil {
		b, _ := json.Marshal(res)
		resp.Result = b
	}
	return resp
}

func decode(args json.RawMessage, v any) error {
	if len(args) == 0 {
		args = []byte("{}")
	}
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("bad arguments: %w", err)
	}
	return nil
}

// Serve listens on the helper socket until ctx ends. panelUser is the account
// the panel runs as; only it and root may connect.
func Serve(ctx context.Context, panelUser string) error {
	u, err := user.Lookup(panelUser)
	if err != nil {
		return fmt.Errorf("the panel user %q doesn't exist: %w", panelUser, err)
	}
	panelUID, _ := strconv.Atoi(u.Uid)
	panelGID, _ := strconv.Atoi(u.Gid)
	if err := os.MkdirAll(filepath.Dir(SocketPath), 0o755); err != nil {
		return err
	}
	os.Remove(SocketPath)
	ln, err := net.Listen("unix", SocketPath)
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := os.Chown(SocketPath, 0, panelGID); err != nil {
		return err
	}
	if err := os.Chmod(SocketPath, 0o660); err != nil {
		return err
	}
	go func() { <-ctx.Done(); ln.Close() }()
	go watchHtaccess(ctx)
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		go handleConn(ctx, c.(*net.UnixConn), panelUID)
	}
}

func peerUID(c *net.UnixConn) (int, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *syscall.Ucred
	var credErr error
	err = raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil {
		return -1, err
	}
	if credErr != nil {
		return -1, credErr
	}
	return int(cred.Uid), nil
}

func handleConn(ctx context.Context, c *net.UnixConn, panelUID int) {
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || (uid != 0 && uid != panelUID) {
		json.NewEncoder(c).Encode(Response{Error: "not allowed"})
		return
	}
	c.SetReadDeadline(time.Now().Add(30 * time.Second))
	var req Request
	if err := json.NewDecoder(c).Decode(&req); err != nil {
		json.NewEncoder(c).Encode(Response{Error: "bad request"})
		return
	}
	c.SetReadDeadline(time.Time{})
	json.NewEncoder(c).Encode(Dispatch(ctx, req))
}

// Call sends one request to the helper and waits for the answer.
func Call(ctx context.Context, action string, args any) (Response, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", SocketPath)
	if err != nil {
		return Response{}, fmt.Errorf("the helper isn't running: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	var raw json.RawMessage
	if args != nil {
		raw, _ = json.Marshal(args)
	}
	if err := json.NewEncoder(conn).Encode(Request{Action: action, Args: raw}); err != nil {
		return Response{}, err
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return Response{}, err
	}
	if !resp.OK {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

// logBuf collects plain-language progress lines (and raw command output).
type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Printf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, format+"\n", a...)
}

func (l *logBuf) Raw(s string) {
	if strings.TrimSpace(s) == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		l.b.WriteString("    " + line + "\n")
	}
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// writeFileAtomic writes data to path via a temporary file and a rename.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".own-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
