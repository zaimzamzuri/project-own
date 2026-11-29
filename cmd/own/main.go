// Command own is Project OWN: the panel, its privileged helper and the
// command-line tool, in one program.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/projectownhq/own/internal/helper"
)

// Version is set at build time with -ldflags "-X main.Version=...".
var Version = "0.1.0-dev"

func usage() {
	fmt.Fprint(os.Stderr, `Project OWN `+Version+`: own your whole stack, in one line.

Usage:
  own panel                 run the web panel (started by systemd)
  own helper                run the privileged helper (started by systemd)
  own helper-run ACTION [JSON]
                            run one helper action directly (root only, for debugging)
  own version               print the version
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "version", "--version", "-v":
		fmt.Println("Project OWN", Version)
	case "helper":
		err = helper.Serve(ctx, envOr("OWN_PANEL_USER", "own"))
	case "helper-run":
		err = helperRun(ctx, os.Args[2:])
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "own: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "own:", err)
		os.Exit(1)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func helperRun(ctx context.Context, args []string) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("helper-run must be run as root")
	}
	if len(args) == 0 {
		fmt.Println("Actions:")
		for _, a := range helper.Actions() {
			fmt.Println(" ", a)
		}
		return nil
	}
	req := helper.Request{Action: args[0]}
	if len(args) > 1 {
		req.Args = json.RawMessage(args[1])
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Minute)
	defer cancel()
	resp := helper.Dispatch(ctx, req)
	if resp.Log != "" {
		fmt.Print(resp.Log)
	}
	if len(resp.Result) > 0 {
		var v any
		json.Unmarshal(resp.Result, &v)
		b, _ := json.MarshalIndent(v, "", "  ")
		fmt.Println(string(b))
	}
	if !resp.OK {
		return fmt.Errorf("%s", resp.Error)
	}
	return nil
}
