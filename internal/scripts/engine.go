// Package scripts runs user JavaScript in a goja sandbox with a small,
// explicit API (tv.*, todos.*, notes.*, notifications.*, sidecard.*,
// schedule.*). No filesystem, network, shell or process access exists in
// the VM: goja ships none, and we only add the functions below.
package scripts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dop251/goja"

	"nova/internal/store"
)

// Host is what the sandbox may ask the server to do.
type Host interface {
	Notify(ctx context.Context, in store.NotificationInput) (*store.Notification, error)
	TVLaunch(ctx context.Context, appID, contentID, mediaType string) error
	TVInput(ctx context.Context, name string) error
	TVKey(ctx context.Context, key string) error
	TVPower(ctx context.Context, state string) (string, error)
	TVStatus(ctx context.Context) (map[string]any, error)
	TVMode(ctx context.Context, mode, mirror string) error
	SidecardSet(ctx context.Context, sc store.Sidecard) error
	SidecardAppend(ctx context.Context, title, body, accent string) error
	DataChanged(kind string)
}

type Options struct {
	DefaultTimeout time.Duration
	MaxTimeout     time.Duration
	MaxLogLines    int
	MaxHostCalls   int
}

type Engine struct {
	host  Host
	store *store.Store
	log   *slog.Logger
	opt   Options
	mu    sync.Mutex
	runs  int
}

type Result struct {
	OK         bool     `json:"ok"`
	Value      any      `json:"value,omitempty"`
	Log        []string `json:"log"`
	Error      string   `json:"error,omitempty"`
	DurationMs int64    `json:"duration_ms"`
	TimedOut   bool     `json:"timed_out,omitempty"`
	HostCalls  int      `json:"host_calls"`
}

func New(host Host, st *store.Store, log *slog.Logger, opt Options) *Engine {
	if opt.DefaultTimeout <= 0 {
		opt.DefaultTimeout = 10 * time.Second
	}
	if opt.MaxTimeout <= 0 {
		opt.MaxTimeout = 120 * time.Second
	}
	if opt.MaxLogLines <= 0 {
		opt.MaxLogLines = 500
	}
	if opt.MaxHostCalls <= 0 {
		opt.MaxHostCalls = 500
	}
	return &Engine{host: host, store: st, log: log, opt: opt}
}

var errHostBudget = errors.New("host call budget exhausted")

// Run executes source with the given timeout (0 = default).
func (e *Engine) Run(ctx context.Context, source string, timeout time.Duration, source_name string) Result {
	if timeout <= 0 {
		timeout = e.opt.DefaultTimeout
	}
	if timeout > e.opt.MaxTimeout {
		timeout = e.opt.MaxTimeout
	}
	start := time.Now()
	res := Result{Log: []string{}}
	vm := goja.New()
	vm.SetMaxCallStackSize(256)
	vm.SetFieldNameMapper(goja.TagFieldNameMapper("json", true))

	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	sb := &sandbox{e: e, vm: vm, ctx: rctx, res: &res}
	sb.install()

	done := make(chan struct{})
	go func() {
		select {
		case <-rctx.Done():
			vm.Interrupt("timeout")
		case <-done:
		}
	}()

	val, err := vm.RunScript(source_name, source)
	close(done)
	res.DurationMs = time.Since(start).Milliseconds()
	res.HostCalls = sb.calls
	if err != nil {
		var ie *goja.InterruptedError
		var so *goja.StackOverflowError
		if errors.As(err, &ie) {
			res.TimedOut = true
			res.Error = fmt.Sprintf("script interrupted after %s (timeout)", timeout)
		} else if errors.As(err, &so) {
			res.Error = "maximum call stack size exceeded"
		} else {
			res.Error = err.Error()
		}
		return res
	}
	res.OK = true
	if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		res.Value = val.Export()
		// Make sure it survives JSON encoding.
		if b, err := json.Marshal(res.Value); err != nil {
			res.Value = val.String()
		} else if len(b) > 64<<10 {
			res.Value = string(b[:64<<10]) + "…(truncated)"
		}
	}
	return res
}

type sandbox struct {
	e     *Engine
	vm    *goja.Runtime
	ctx   context.Context
	res   *Result
	calls int
}

func (sb *sandbox) logf(format string, a ...any) {
	if len(sb.res.Log) >= sb.e.opt.MaxLogLines {
		if len(sb.res.Log) == sb.e.opt.MaxLogLines {
			sb.res.Log = append(sb.res.Log, "…log truncated")
		}
		return
	}
	line := fmt.Sprintf(format, a...)
	if len(line) > 2000 {
		line = line[:2000] + "…"
	}
	sb.res.Log = append(sb.res.Log, line)
}

func (sb *sandbox) budget() {
	sb.calls++
	if sb.calls > sb.e.opt.MaxHostCalls {
		panic(sb.vm.NewGoError(errHostBudget))
	}
	if sb.ctx.Err() != nil {
		panic(sb.vm.NewGoError(sb.ctx.Err()))
	}
}

func (sb *sandbox) throw(err error) {
	if err != nil {
		panic(sb.vm.NewGoError(err))
	}
}

func fmtArg(v goja.Value) string {
	if v == nil {
		return "undefined"
	}
	ex := v.Export()
	switch ex.(type) {
	case string, nil, bool, int64, float64, int:
		return v.String()
	}
	if b, err := json.Marshal(ex); err == nil {
		return string(b)
	}
	return v.String()
}

func (sb *sandbox) install() {
	vm := sb.vm
	// console
	console := vm.NewObject()
	logFn := func(prefix string) func(goja.FunctionCall) goja.Value {
		return func(c goja.FunctionCall) goja.Value {
			parts := make([]string, 0, len(c.Arguments))
			for _, a := range c.Arguments {
				parts = append(parts, fmtArg(a))
			}
			sb.logf("%s%s", prefix, strings.Join(parts, " "))
			return goja.Undefined()
		}
	}
	console.Set("log", logFn(""))
	console.Set("info", logFn(""))
	console.Set("warn", logFn("warn: "))
	console.Set("error", logFn("error: "))
	vm.Set("console", console)
	vm.Set("print", logFn(""))

	vm.Set("sleep", func(ms int) {
		sb.budget()
		if ms < 0 {
			ms = 0
		}
		if ms > 10000 {
			ms = 10000
		}
		select {
		case <-time.After(time.Duration(ms) * time.Millisecond):
		case <-sb.ctx.Done():
		}
	})
	vm.Set("now", func() string { return time.Now().Format(time.RFC3339) })

	sb.installTV()
	sb.installTodos()
	sb.installNotes()
	sb.installNotifications()
	sb.installSidecard()
	sb.installSchedule()
}

func optString(o *goja.Object, key string) string {
	if o == nil {
		return ""
	}
	v := o.Get(key)
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return ""
	}
	return v.String()
}

func optInt(o *goja.Object, key string) int {
	if o == nil {
		return 0
	}
	v := o.Get(key)
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return 0
	}
	return int(v.ToInteger())
}

func optBool(o *goja.Object, key string) bool {
	if o == nil {
		return false
	}
	v := o.Get(key)
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return false
	}
	return v.ToBoolean()
}

func optStrings(o *goja.Object, key string) []string {
	if o == nil {
		return nil
	}
	v := o.Get(key)
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil
	}
	ex, ok := v.Export().([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(ex))
	for _, x := range ex {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

func objArg(c goja.FunctionCall, i int) *goja.Object {
	if len(c.Arguments) <= i {
		return nil
	}
	if o, ok := c.Arguments[i].(*goja.Object); ok {
		return o
	}
	return nil
}

func strArg(c goja.FunctionCall, i int) string {
	if len(c.Arguments) <= i {
		return ""
	}
	v := c.Arguments[i]
	if goja.IsUndefined(v) || goja.IsNull(v) {
		return ""
	}
	return v.String()
}

func (sb *sandbox) toJS(v any) goja.Value {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return sb.vm.ToValue(out)
}

// ---- tv ----

func (sb *sandbox) installTV() {
	vm := sb.vm
	tv := vm.NewObject()
	tv.Set("alert", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		in := notifInput(c, "alert")
		n, err := sb.e.host.Notify(sb.ctx, in)
		sb.throw(err)
		return sb.toJS(n)
	})
	tv.Set("notify", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		in := notifInput(c, "notification")
		n, err := sb.e.host.Notify(sb.ctx, in)
		sb.throw(err)
		return sb.toJS(n)
	})
	tv.Set("launch", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(sb.e.host.TVLaunch(sb.ctx, strArg(c, 0), strArg(c, 1), strArg(c, 2)))
		return vm.ToValue(true)
	})
	tv.Set("input", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(sb.e.host.TVInput(sb.ctx, strArg(c, 0)))
		return vm.ToValue(true)
	})
	tv.Set("volume", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		dir := strings.ToLower(strArg(c, 0))
		key := map[string]string{"up": "VolumeUp", "+": "VolumeUp", "down": "VolumeDown", "-": "VolumeDown", "mute": "VolumeMute", "": "VolumeMute"}[dir]
		if key == "" {
			sb.throw(fmt.Errorf("tv.volume: use 'up', 'down' or 'mute'"))
		}
		n := 1
		if len(c.Arguments) > 1 {
			n = int(c.Arguments[1].ToInteger())
		}
		if n < 1 {
			n = 1
		}
		if n > 20 {
			n = 20
		}
		for i := 0; i < n; i++ {
			sb.throw(sb.e.host.TVKey(sb.ctx, key))
			if n > 1 {
				time.Sleep(150 * time.Millisecond)
			}
		}
		return vm.ToValue(true)
	})
	tv.Set("power", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		st, err := sb.e.host.TVPower(sb.ctx, strings.ToLower(strArg(c, 0)))
		sb.throw(err)
		return vm.ToValue(st)
	})
	tv.Set("key", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(sb.e.host.TVKey(sb.ctx, strArg(c, 0)))
		return vm.ToValue(true)
	})
	tv.Set("status", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		st, err := sb.e.host.TVStatus(sb.ctx)
		sb.throw(err)
		return sb.toJS(st)
	})
	// tv.mode("plane" | "dashboard", "planes"): plane mode on/off.
	tv.Set("mode", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(sb.e.host.TVMode(sb.ctx, strArg(c, 0), strArg(c, 1)))
		return vm.ToValue(true)
	})
	vm.Set("tv", tv)
}

func notifInput(c goja.FunctionCall, kind string) store.NotificationInput {
	in := store.NotificationInput{Kind: kind, Source: "script"}
	// alert("title", "body", {opts}) or alert({title, body, ...})
	if o := objArg(c, 0); o != nil && len(c.Arguments) == 1 {
		in.Title, in.Body = optString(o, "title"), optString(o, "body")
		fill(&in, o)
		return in
	}
	in.Title, in.Body = strArg(c, 0), strArg(c, 1)
	fill(&in, objArg(c, 2))
	return in
}

func fill(in *store.NotificationInput, o *goja.Object) {
	if o == nil {
		return
	}
	in.Level, in.Priority = optString(o, "level"), optString(o, "priority")
	in.Color, in.Icon = optString(o, "color"), optString(o, "icon")
	in.DurationS = optInt(o, "duration_s")
	if in.DurationS == 0 {
		in.DurationS = optInt(o, "duration")
	}
	in.Sound, in.Interrupt = optBool(o, "sound"), optBool(o, "interrupt")
	if v := o.Get("fullscreen"); v != nil && !goja.IsUndefined(v) {
		b := v.ToBoolean()
		in.Fullscreen = &b
	}
}

// ---- todos ----

func (sb *sandbox) installTodos() {
	vm := sb.vm
	st := sb.e.store
	todos := vm.NewObject()
	todos.Set("lists", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		ls, err := st.Lists(sb.ctx)
		sb.throw(err)
		return sb.toJS(ls)
	})
	todos.Set("items", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		o := objArg(c, 0)
		var f store.ItemFilter
		if o != nil {
			if v := o.Get("list_id"); v != nil && !goja.IsUndefined(v) {
				id := v.ToInteger()
				f.ListID = &id
			}
			if v := o.Get("done"); v != nil && !goja.IsUndefined(v) {
				b := v.ToBoolean()
				f.Done = &b
			}
			f.Tag, f.Search = optString(o, "tag"), optString(o, "q")
			f.Limit = optInt(o, "limit")
		}
		items, err := st.Items(sb.ctx, f)
		sb.throw(err)
		return sb.toJS(items)
	})
	todos.Set("add", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		title := strArg(c, 0)
		in := store.ItemInput{Title: &title}
		itemOpts(&in, objArg(c, 1))
		it, err := st.CreateItem(sb.ctx, in)
		sb.throw(err)
		sb.e.host.DataChanged("todos")
		return sb.toJS(it)
	})
	todos.Set("update", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		id := c.Argument(0).ToInteger()
		var in store.ItemInput
		itemOpts(&in, objArg(c, 1))
		if o := objArg(c, 1); o != nil {
			if v := o.Get("title"); v != nil && !goja.IsUndefined(v) {
				t := v.String()
				in.Title = &t
			}
		}
		it, err := st.UpdateItem(sb.ctx, id, in)
		sb.throw(err)
		sb.e.host.DataChanged("todos")
		return sb.toJS(it)
	})
	todos.Set("complete", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		done := true
		if len(c.Arguments) > 1 {
			done = c.Arguments[1].ToBoolean()
		}
		it, err := st.UpdateItem(sb.ctx, c.Argument(0).ToInteger(), store.ItemInput{Done: &done})
		sb.throw(err)
		sb.e.host.DataChanged("todos")
		return sb.toJS(it)
	})
	todos.Set("delete", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(st.DeleteItem(sb.ctx, c.Argument(0).ToInteger()))
		sb.e.host.DataChanged("todos")
		return vm.ToValue(true)
	})
	todos.Set("addList", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		l, err := st.CreateList(sb.ctx, strArg(c, 0), strArg(c, 1))
		sb.throw(err)
		sb.e.host.DataChanged("todos")
		return sb.toJS(l)
	})
	vm.Set("todos", todos)
}

func itemOpts(in *store.ItemInput, o *goja.Object) {
	if o == nil {
		return
	}
	if v := o.Get("list_id"); v != nil && !goja.IsUndefined(v) {
		id := v.ToInteger()
		in.ListID = &id
	}
	if v := o.Get("notes"); v != nil && !goja.IsUndefined(v) {
		n := v.String()
		in.Notes = &n
	}
	if v := o.Get("priority"); v != nil && !goja.IsUndefined(v) {
		p := int(v.ToInteger())
		in.Priority = &p
	}
	if v := o.Get("done"); v != nil && !goja.IsUndefined(v) {
		d := v.ToBoolean()
		in.Done = &d
	}
	if tags := optStrings(o, "tags"); tags != nil {
		in.Tags = &tags
	}
	if due := optString(o, "due_at"); due != "" {
		if t, err := time.Parse(time.RFC3339, due); err == nil {
			in.DueAt = &t
		}
	}
	in.ClearDue = optBool(o, "clear_due")
}

// ---- notes ----

func (sb *sandbox) installNotes() {
	vm := sb.vm
	st := sb.e.store
	notes := vm.NewObject()
	notes.Set("list", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		ns, err := st.Notes(sb.ctx)
		sb.throw(err)
		return sb.toJS(ns)
	})
	notes.Set("add", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		title, body := strArg(c, 0), strArg(c, 1)
		in := store.NoteInput{Title: &title, Body: &body}
		if o := objArg(c, 2); o != nil {
			p := optBool(o, "pinned")
			in.Pinned = &p
			if col := optString(o, "color"); col != "" {
				in.Color = &col
			}
		}
		n, err := st.CreateNote(sb.ctx, in)
		sb.throw(err)
		sb.e.host.DataChanged("notes")
		return sb.toJS(n)
	})
	notes.Set("update", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		var in store.NoteInput
		if o := objArg(c, 1); o != nil {
			if v := o.Get("title"); v != nil && !goja.IsUndefined(v) {
				t := v.String()
				in.Title = &t
			}
			if v := o.Get("body"); v != nil && !goja.IsUndefined(v) {
				b := v.String()
				in.Body = &b
			}
			if v := o.Get("pinned"); v != nil && !goja.IsUndefined(v) {
				p := v.ToBoolean()
				in.Pinned = &p
			}
		}
		n, err := st.UpdateNote(sb.ctx, c.Argument(0).ToInteger(), in)
		sb.throw(err)
		sb.e.host.DataChanged("notes")
		return sb.toJS(n)
	})
	notes.Set("delete", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(st.DeleteNote(sb.ctx, c.Argument(0).ToInteger()))
		sb.e.host.DataChanged("notes")
		return vm.ToValue(true)
	})
	notes.Set("quicktext", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		if len(c.Arguments) == 0 {
			v, err := st.GetKV(sb.ctx, "quicktext")
			sb.throw(err)
			return vm.ToValue(v)
		}
		sb.throw(st.SetKV(sb.ctx, "quicktext", strArg(c, 0)))
		sb.e.host.DataChanged("notes")
		return vm.ToValue(true)
	})
	vm.Set("notes", notes)
}

// ---- notifications & sidecard ----

func (sb *sandbox) installNotifications() {
	vm := sb.vm
	st := sb.e.store
	n := vm.NewObject()
	n.Set("send", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		out, err := sb.e.host.Notify(sb.ctx, notifInput(c, "notification"))
		sb.throw(err)
		return sb.toJS(out)
	})
	n.Set("list", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		f := store.NotifFilter{Limit: 50}
		if o := objArg(c, 0); o != nil {
			f.Unread = optBool(o, "unread")
			if l := optInt(o, "limit"); l > 0 {
				f.Limit = l
			}
		}
		ns, err := st.Notifications(sb.ctx, f)
		sb.throw(err)
		return sb.toJS(ns)
	})
	n.Set("markRead", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		var id int64
		if len(c.Arguments) > 0 {
			id = c.Arguments[0].ToInteger()
		}
		sb.throw(st.MarkRead(sb.ctx, id, true))
		return vm.ToValue(true)
	})
	vm.Set("notifications", n)
}

func (sb *sandbox) installSidecard() {
	vm := sb.vm
	st := sb.e.store
	sc := vm.NewObject()
	sc.Set("get", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		card, err := st.GetSidecard(sb.ctx)
		sb.throw(err)
		entries, _ := st.SidecardEntries(sb.ctx)
		return sb.toJS(map[string]any{"card": card, "entries": entries})
	})
	sc.Set("set", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		o := objArg(c, 0)
		card := store.Sidecard{Headline: optString(o, "headline"), Body: optString(o, "body"), Accent: optString(o, "accent"), Timestamp: optString(o, "timestamp"), Source: "script"}
		card.Bullets = optStrings(o, "bullets")
		if o != nil {
			if rows, ok := o.Get("rows").Export().([]any); ok {
				for _, r := range rows {
					if m, ok := r.(map[string]any); ok {
						card.Rows = append(card.Rows, store.SidecardRow{Key: fmt.Sprint(m["key"]), Value: fmt.Sprint(m["value"])})
					}
				}
			}
		}
		sb.throw(sb.e.host.SidecardSet(sb.ctx, card))
		return vm.ToValue(true)
	})
	sc.Set("append", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(sb.e.host.SidecardAppend(sb.ctx, strArg(c, 0), strArg(c, 1), strArg(c, 2)))
		return vm.ToValue(true)
	})
	sc.Set("clear", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(st.ClearSidecard(sb.ctx))
		sb.throw(sb.e.host.SidecardSet(sb.ctx, store.Sidecard{}))
		return vm.ToValue(true)
	})
	vm.Set("sidecard", sc)
}

// ---- schedule ----

func (sb *sandbox) installSchedule() {
	vm := sb.vm
	st := sb.e.store
	sch := vm.NewObject()
	// schedule.at("2026-12-05T18:00:00Z" | "18:30", scriptNameOrSource, label?)
	sch.Set("at", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		when := strArg(c, 0)
		t, err := time.Parse(time.RFC3339, when)
		if err != nil {
			t, err = store.NextDaily(when, time.Now())
			sb.throw(err)
		}
		in := store.ScheduleInput{Kind: "at", RunAt: t, Label: strArg(c, 2)}
		sb.resolveTarget(&in, strArg(c, 1))
		out, err := st.CreateSchedule(sb.ctx, in)
		sb.throw(err)
		return sb.toJS(out)
	})
	// schedule.every("30m" | "2h" | "day@07:00", scriptNameOrSource, label?)
	sch.Set("every", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		spec := strings.TrimSpace(strArg(c, 0))
		in := store.ScheduleInput{Kind: "every", Label: strArg(c, 2)}
		if strings.HasPrefix(spec, "day@") {
			in.AtTime = strings.TrimPrefix(spec, "day@")
		} else {
			d, err := time.ParseDuration(spec)
			if err != nil {
				sb.throw(fmt.Errorf("schedule.every: use a duration like 30m, 2h, or day@HH:MM"))
			}
			in.IntervalS = int(d.Seconds())
		}
		sb.resolveTarget(&in, strArg(c, 1))
		out, err := st.CreateSchedule(sb.ctx, in)
		sb.throw(err)
		return sb.toJS(out)
	})
	sch.Set("list", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		ls, err := st.Schedules(sb.ctx)
		sb.throw(err)
		return sb.toJS(ls)
	})
	sch.Set("cancel", func(c goja.FunctionCall) goja.Value {
		sb.budget()
		sb.throw(st.DeleteSchedule(sb.ctx, c.Argument(0).ToInteger()))
		return vm.ToValue(true)
	})
	vm.Set("schedule", sch)
}

// resolveTarget treats the argument as a saved script name when one exists,
// else as inline source.
func (sb *sandbox) resolveTarget(in *store.ScheduleInput, target string) {
	target = strings.TrimSpace(target)
	if target == "" {
		sb.throw(fmt.Errorf("schedule: a script name or source is required"))
	}
	if !strings.ContainsAny(target, "(;{\n") {
		if sc, err := sb.e.store.GetScriptByName(sb.ctx, target); err == nil {
			in.ScriptID = &sc.ID
			if in.Label == "" {
				in.Label = sc.Name
			}
			return
		}
	}
	in.Source = target
}

// ---- scheduler ----

// RunScheduler executes due schedules until ctx ends.
func (e *Engine) RunScheduler(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		due, err := e.store.DueSchedules(ctx)
		if err != nil {
			e.log.Warn("scheduler", "err", err)
			continue
		}
		for _, sh := range due {
			src := sh.Source
			name := sh.Label
			if sh.ScriptID != nil {
				sc, err := e.store.GetScript(ctx, *sh.ScriptID)
				if err != nil {
					_ = e.store.CompleteScheduleRun(ctx, sh, "script missing: "+err.Error())
					continue
				}
				src, name = sc.Source, sc.Name
			}
			res := e.Run(ctx, src, 0, "schedule:"+name)
			summary := "ok"
			if !res.OK {
				summary = "error: " + res.Error
			}
			if len(res.Log) > 0 {
				summary += " | " + strings.Join(res.Log, " / ")
			}
			e.log.Info("scheduled script ran", "schedule", sh.ID, "label", name, "ok", res.OK, "ms", res.DurationMs)
			if sh.ScriptID != nil {
				e.store.RecordScriptRun(ctx, *sh.ScriptID, summary)
			}
			_ = e.store.CompleteScheduleRun(ctx, sh, summary)
		}
	}
}
