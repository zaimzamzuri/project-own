package main

// `own mcp` is Project OWN's MCP server on standard input and output, for
// AI assistants that start a command, usually through SSH:
//
//	ssh -T root@my-server own mcp
//
// Each line is one MCP message. It goes to the panel through the root-only
// socket, and the panel's answer comes back as one line. Root can see
// everything but changes nothing unless --allow-changes is given; with
// --token-file, it has only that API token's access.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

func mcpCommand(ctx context.Context, args []string) error {
	allow, tokenFile := false, ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--allow-changes":
			allow = true
		case "--token-file":
			if i+1 >= len(args) {
				return errors.New("--token-file needs the file that holds the token")
			}
			i++
			tokenFile = args[i]
		default:
			return fmt.Errorf("unknown option %q (see: own help)", args[i])
		}
	}
	if os.Geteuid() != 0 {
		return errors.New("run this as root, such as: ssh -T root@my-server own mcp (or with sudo)")
	}
	token := ""
	if tokenFile != "" {
		b, err := os.ReadFile(tokenFile)
		if err != nil {
			return err
		}
		token = strings.TrimSpace(string(b))
	}
	hc := cliClient()
	hc.Timeout = 5 * time.Minute

	var mu sync.Mutex
	out := bufio.NewWriter(os.Stdout)
	send := func(b []byte) {
		mu.Lock()
		defer mu.Unlock()
		out.Write(b)
		out.WriteByte('\n')
		out.Flush()
	}
	// Messages are handled side by side, so a long tool call doesn't hold
	// up the next one (or a ping).
	var wg sync.WaitGroup
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 4<<20)
	for in.Scan() {
		msg := bytes.TrimSpace(in.Bytes())
		if len(msg) == 0 {
			continue
		}
		msg = append([]byte(nil), msg...)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if b := mcpForward(ctx, hc, msg, token, allow); b != nil {
				send(b)
			}
		}()
	}
	wg.Wait()
	return in.Err()
}

// mcpForward hands one message to the panel and returns the line to write
// back, or nil when there's nothing to say.
func mcpForward(ctx context.Context, hc *http.Client, msg []byte, token string, allow bool) []byte {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://own/api/mcp", bytes.NewReader(msg))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if allow {
		req.Header.Set("X-Own-Allow-Changes", "yes")
	}
	resp, err := hc.Do(req)
	var body []byte
	if err == nil {
		body, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusAccepted {
			return nil
		}
		var rpc struct {
			JSONRPC string `json:"jsonrpc"`
		}
		var line bytes.Buffer
		if json.Unmarshal(body, &rpc) == nil && rpc.JSONRPC != "" && json.Compact(&line, body) == nil {
			return line.Bytes()
		}
	}
	// The panel didn't take the message (it isn't running, or the token
	// was refused). Answer a request with the reason, so the assistant can
	// pass it on.
	var m struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(msg, &m) != nil || len(m.ID) == 0 {
		return nil
	}
	reason := "the Project OWN panel isn't running; try: sudo systemctl restart own-panel"
	if err == nil {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			reason = e.Error
		} else {
			reason = resp.Status
		}
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32000, "message": reason}})
	return b
}
