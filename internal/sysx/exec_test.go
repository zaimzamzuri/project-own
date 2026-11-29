package sysx

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLimitedBufferKeepsTheEnd(t *testing.T) {
	var b limitedBuffer
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&b, `{"message_type":"status","files_done":%d}`+"\n", i)
	}
	b.Write([]byte(`{"message_type":"summary","snapshot_id":"aaedf07c"}` + "\n"))
	out := b.String()
	if len(out) > maxOutput+200 {
		t.Errorf("kept %d bytes, over the limit", len(out))
	}
	if !strings.HasPrefix(out, `{"message_type":"status","files_done":0}`) {
		t.Error("the start was lost")
	}
	if !strings.HasSuffix(out, `"snapshot_id":"aaedf07c"}`+"\n") {
		t.Error("the end (restic's summary) was lost")
	}
	if !strings.Contains(out, "bytes of output left out") {
		t.Error("no note where the middle was left out")
	}
	// the part after the note starts at a whole line
	after := out[strings.Index(out, "left out ...]\n")+len("left out ...]\n"):]
	if !strings.HasPrefix(after, `{"message_type":"status"`) {
		t.Errorf("the end part starts mid-line: %.60q", after)
	}
	var short limitedBuffer
	short.Write([]byte("hello\n"))
	if short.String() != "hello\n" {
		t.Errorf("short output changed: %q", short.String())
	}
}

func TestRunKeepsTheLastLines(t *testing.T) {
	// a long-running command's error is in its last lines
	r, err := Run(context.Background(), 30*time.Second, nil, "sh", "-c", `i=0; while [ $i -lt 20000 ]; do echo "progress line $i"; i=$((i+1)); done; echo "the real error" >&2; exit 3`)
	if err == nil || r.Code != 3 {
		t.Fatalf("err %v code %d", err, r.Code)
	}
	if !strings.Contains(Tail(r.Output, 2), "the real error") {
		t.Errorf("the error at the end was lost: %q", Tail(r.Output, 2))
	}
}
