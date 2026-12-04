package scripts

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nova/internal/store"
)

type fakeHost struct{ notes []string }

func (f *fakeHost) Notify(ctx context.Context, in store.NotificationInput) (*store.Notification, error) {
	f.notes = append(f.notes, in.Title)
	return &store.Notification{ID: 1, Title: in.Title}, nil
}
func (f *fakeHost) TVLaunch(context.Context, string, string, string) error { return nil }
func (f *fakeHost) TVInput(context.Context, string) error                  { return nil }
func (f *fakeHost) TVKey(context.Context, string) error                    { return nil }
func (f *fakeHost) TVPower(context.Context, string) (string, error)        { return "PowerOn", nil }
func (f *fakeHost) TVStatus(context.Context) (map[string]any, error)       { return map[string]any{}, nil }
func (f *fakeHost) TVMode(context.Context, string, string) error           { return nil }
func (f *fakeHost) SidecardSet(context.Context, store.Sidecard) error      { return nil }
func (f *fakeHost) SidecardAppend(context.Context, string, string, string) error {
	return nil
}
func (f *fakeHost) DataChanged(string) {}

func engine(t *testing.T) (*Engine, *fakeHost) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	h := &fakeHost{}
	return New(h, st, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{DefaultTimeout: 2 * time.Second, MaxTimeout: 3 * time.Second}), h
}

func TestSandboxHasNoEscapeHatches(t *testing.T) {
	e, _ := engine(t)
	for _, src := range []string{
		`require("fs")`,
		`require("child_process").exec("calc")`,
		`process.exit(1)`,
		`import("fs")`,
		`new (Function("return this"))().process`,
		`globalThis.require`,
		`fetch("http://example.com")`,
		`XMLHttpRequest`,
		`Deno.readTextFile("x")`,
	} {
		r := e.Run(context.Background(), src, 0, "t")
		if r.OK && r.Value != nil {
			t.Errorf("%q should not produce a value, got %v", src, r.Value)
		}
		if r.OK && r.Value == nil {
			continue // evaluated to undefined: nothing to abuse
		}
		if !strings.Contains(r.Error, "not defined") && !strings.Contains(r.Error, "not a function") && !strings.Contains(r.Error, "SyntaxError") && !strings.Contains(r.Error, "Cannot read") && !strings.Contains(r.Error, "not supported") {
			t.Errorf("%q: unexpected error %q", src, r.Error)
		}
	}
	// The global object exposes only our API.
	r := e.Run(context.Background(), `Object.keys(globalThis).sort().join(",")`, 0, "t")
	if !r.OK {
		t.Fatal(r.Error)
	}
	got := r.Value.(string)
	for _, forbidden := range []string{"require", "process", "fs", "os", "fetch", "eval_go"} {
		if strings.Contains(","+got+",", ","+forbidden+",") {
			t.Errorf("global %q exposed: %s", forbidden, got)
		}
	}
}

func TestSandboxTimeoutInterruptsInfiniteLoop(t *testing.T) {
	e, _ := engine(t)
	start := time.Now()
	r := e.Run(context.Background(), `while(true){}`, 500*time.Millisecond, "loop")
	if r.OK || !r.TimedOut {
		t.Fatalf("expected timeout, got ok=%v err=%q", r.OK, r.Error)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("interrupt took %s", d)
	}
	// Timeouts above the max are clamped, not honoured.
	start = time.Now()
	r = e.Run(context.Background(), `while(true){}`, time.Hour, "loop")
	if !r.TimedOut || time.Since(start) > 5*time.Second {
		t.Fatalf("max timeout not enforced: %+v after %s", r, time.Since(start))
	}
}

func TestSandboxRecursionAndMemory(t *testing.T) {
	e, _ := engine(t)
	r := e.Run(context.Background(), `function f(){return f()+1}; f()`, 0, "rec")
	if r.OK || !strings.Contains(strings.ToLower(r.Error), "stack") {
		t.Errorf("deep recursion: ok=%v err=%q", r.OK, r.Error)
	}
	// Allocation bombs end at the deadline instead of taking the server down.
	r = e.Run(context.Background(), `let a=[]; while(true){a.push(new Array(1e5).fill("x"))}`, 500*time.Millisecond, "mem")
	if r.OK || !r.TimedOut {
		t.Errorf("allocation loop: ok=%v err=%q", r.OK, r.Error)
	}
}

func TestSandboxHostCallBudget(t *testing.T) {
	e, h := engine(t)
	r := e.Run(context.Background(), `for(let i=0;i<10000;i++){tv.notify("n"+i,"b")}`, 0, "budget")
	if r.OK {
		t.Fatalf("budget not enforced: %d calls made", len(h.notes))
	}
	if len(h.notes) > 600 {
		t.Fatalf("too many host calls got through: %d", len(h.notes))
	}
}

func TestSandboxHappyPath(t *testing.T) {
	e, h := engine(t)
	r := e.Run(context.Background(), `const l = todos.lists(); tv.notify("hi", "there"); console.log("x"); l.length`, 0, "ok")
	if !r.OK || r.Value == nil || len(h.notes) != 1 || len(r.Log) != 1 {
		t.Fatalf("%+v", r)
	}
}
