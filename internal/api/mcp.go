package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"nova/internal/store"
)

// A minimal Model Context Protocol server over Streamable HTTP (JSON
// responses, no SSE stream): POST /mcp with JSON-RPC 2.0. Authentication is
// the same bearer token as the REST API.

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcErr         `json:"error,omitempty"`
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	run         func(ctx context.Context, p Principal, args map[string]any) (any, error)
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	} else {
		m["required"] = []string{}
	}
	return m
}

func prop(t, desc string) map[string]any { return map[string]any{"type": t, "description": desc} }

func argStr(a map[string]any, k string) string {
	if v, ok := a[k]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func argInt(a map[string]any, k string) (int64, bool) {
	switch v := a[k].(type) {
	case float64:
		return int64(v), true
	case int64:
		return v, true
	case string:
		var n int64
		_, err := fmt.Sscan(v, &n)
		return n, err == nil
	}
	return 0, false
}

func argBool(a map[string]any, k string) (bool, bool) {
	switch v := a[k].(type) {
	case bool:
		return v, true
	case string:
		return v == "true" || v == "1", true
	}
	return false, false
}

func argStrs(a map[string]any, k string) []string {
	arr, ok := a[k].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

func (s *Server) mcpTools() []mcpTool {
	st := s.store
	notifIn := func(a map[string]any, kind string) store.NotificationInput {
		in := store.NotificationInput{Kind: kind, Title: argStr(a, "title"), Body: argStr(a, "body"), Level: argStr(a, "level"), Priority: argStr(a, "priority"), Color: argStr(a, "color"), Icon: argStr(a, "icon")}
		if d, ok := argInt(a, "duration_s"); ok {
			in.DurationS = int(d)
		}
		in.Sound, _ = argBool(a, "sound")
		in.Interrupt, _ = argBool(a, "interrupt")
		if f, ok := argBool(a, "fullscreen"); ok {
			in.Fullscreen = &f
		}
		return in
	}
	itemIn := func(a map[string]any) store.ItemInput {
		var in store.ItemInput
		if v, ok := a["title"]; ok {
			t := fmt.Sprint(v)
			in.Title = &t
		}
		if v, ok := a["notes"]; ok {
			n := fmt.Sprint(v)
			in.Notes = &n
		}
		if id, ok := argInt(a, "list_id"); ok {
			in.ListID = &id
		}
		if p, ok := argInt(a, "priority"); ok {
			pi := int(p)
			in.Priority = &pi
		}
		if d, ok := argBool(a, "done"); ok {
			in.Done = &d
		}
		if tags := argStrs(a, "tags"); tags != nil {
			in.Tags = &tags
		}
		if due := argStr(a, "due_at"); due != "" {
			if t, err := time.Parse(time.RFC3339, due); err == nil {
				in.DueAt = &t
			}
		}
		in.ClearDue, _ = argBool(a, "clear_due")
		return in
	}
	notifProps := map[string]any{
		"title": prop("string", "Short headline"), "body": prop("string", "Longer text"),
		"level":      prop("string", "info | warn | urgent (urgent implies interrupt)"),
		"duration_s": prop("integer", "Seconds to show (default 10, alerts 20)"),
		"sound":      prop("boolean", "Play a chime"), "interrupt": prop("boolean", "Power the TV on and bring the dashboard forward"),
		"color": prop("string", "Accent color hex"), "icon": prop("string", "Short emoji or label"), "fullscreen": prop("boolean", "Full-screen instead of corner toast"),
	}
	return []mcpTool{
		{Name: "todos_lists", Description: "List todo lists with open/done counts.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) { return st.Lists(ctx) }},
		{Name: "todos_items", Description: "List todo items, optionally filtered.", InputSchema: obj(map[string]any{"list_id": prop("integer", "Only this list"), "done": prop("boolean", "Only done/undone"), "tag": prop("string", "Only this tag"), "q": prop("string", "Text search"), "limit": prop("integer", "Max items")}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				var f store.ItemFilter
				if id, ok := argInt(a, "list_id"); ok {
					f.ListID = &id
				}
				if d, ok := argBool(a, "done"); ok {
					f.Done = &d
				}
				f.Tag, f.Search = argStr(a, "tag"), argStr(a, "q")
				if l, ok := argInt(a, "limit"); ok {
					f.Limit = int(l)
				}
				return st.Items(ctx, f)
			}},
		{Name: "todos_add", Description: "Create a todo item.", InputSchema: obj(map[string]any{"title": prop("string", "Title"), "list_id": prop("integer", "List id (default first list)"), "notes": prop("string", "Notes"), "due_at": prop("string", "RFC3339 due time"), "priority": prop("integer", "0 none, 1 low, 2 medium, 3 high"), "tags": map[string]any{"type": "array", "items": prop("string", "tag")}}, "title"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				it, err := st.CreateItem(ctx, itemIn(a))
				if err == nil {
					s.DataChanged("todos")
				}
				return it, err
			}},
		{Name: "todos_update", Description: "Update fields of a todo item.", InputSchema: obj(map[string]any{"id": prop("integer", "Item id"), "title": prop("string", ""), "notes": prop("string", ""), "due_at": prop("string", "RFC3339"), "clear_due": prop("boolean", ""), "priority": prop("integer", ""), "tags": map[string]any{"type": "array", "items": prop("string", "")}, "list_id": prop("integer", "Move to list"), "done": prop("boolean", "")}, "id"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				id, _ := argInt(a, "id")
				it, err := st.UpdateItem(ctx, id, itemIn(a))
				if err == nil {
					s.DataChanged("todos")
				}
				return it, err
			}},
		{Name: "todos_complete", Description: "Mark a todo done (or not done with done=false).", InputSchema: obj(map[string]any{"id": prop("integer", "Item id"), "done": prop("boolean", "default true")}, "id"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				id, _ := argInt(a, "id")
				done := true
				if d, ok := argBool(a, "done"); ok {
					done = d
				}
				it, err := st.UpdateItem(ctx, id, store.ItemInput{Done: &done})
				if err == nil {
					s.DataChanged("todos")
				}
				return it, err
			}},
		{Name: "todos_delete", Description: "Delete a todo item.", InputSchema: obj(map[string]any{"id": prop("integer", "Item id")}, "id"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				id, _ := argInt(a, "id")
				err := st.DeleteItem(ctx, id)
				if err == nil {
					s.DataChanged("todos")
				}
				return map[string]any{"deleted": id}, err
			}},
		{Name: "notes_list", Description: "List notes (pinned ones show on the TV).", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) { return st.Notes(ctx) }},
		{Name: "notes_add", Description: "Create a note.", InputSchema: obj(map[string]any{"title": prop("string", ""), "body": prop("string", ""), "pinned": prop("boolean", "Show on the TV notes panel")}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				t, b := argStr(a, "title"), argStr(a, "body")
				in := store.NoteInput{Title: &t, Body: &b}
				if p, ok := argBool(a, "pinned"); ok {
					in.Pinned = &p
				}
				n, err := st.CreateNote(ctx, in)
				if err == nil {
					s.DataChanged("notes")
				}
				return n, err
			}},
		{Name: "notes_update", Description: "Update a note.", InputSchema: obj(map[string]any{"id": prop("integer", ""), "title": prop("string", ""), "body": prop("string", ""), "pinned": prop("boolean", "")}, "id"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				id, _ := argInt(a, "id")
				var in store.NoteInput
				if v, ok := a["title"]; ok {
					t := fmt.Sprint(v)
					in.Title = &t
				}
				if v, ok := a["body"]; ok {
					b := fmt.Sprint(v)
					in.Body = &b
				}
				if p, ok := argBool(a, "pinned"); ok {
					in.Pinned = &p
				}
				n, err := st.UpdateNote(ctx, id, in)
				if err == nil {
					s.DataChanged("notes")
				}
				return n, err
			}},
		{Name: "notes_delete", Description: "Delete a note.", InputSchema: obj(map[string]any{"id": prop("integer", "")}, "id"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				id, _ := argInt(a, "id")
				err := st.DeleteNote(ctx, id)
				if err == nil {
					s.DataChanged("notes")
				}
				return map[string]any{"deleted": id}, err
			}},
		{Name: "quicktext_get", Description: "Read the TV scratchpad text.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				v, err := st.GetKV(ctx, "quicktext")
				return map[string]any{"text": v}, err
			}},
		{Name: "quicktext_set", Description: "Replace the TV scratchpad text.", InputSchema: obj(map[string]any{"text": prop("string", "")}, "text"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				err := st.SetKV(ctx, "quicktext", argStr(a, "text"))
				if err == nil {
					s.DataChanged("notes")
				}
				return map[string]any{"ok": err == nil}, err
			}},
		{Name: "notify", Description: "Show a popup notification on the TV (and web UI). Stored in history.", InputSchema: obj(notifProps, "title"),
			run: func(ctx context.Context, p Principal, a map[string]any) (any, error) {
				in := notifIn(a, "notification")
				in.Source = p.Name
				return s.deliver(ctx, in)
			}},
		{Name: "alert", Description: "Full-screen alert on the TV. priority low|normal|high|urgent; interrupt powers the TV on and brings the dashboard forward.", InputSchema: obj(map[string]any{"title": prop("string", ""), "body": prop("string", ""), "priority": prop("string", "low | normal | high | urgent"), "duration_s": prop("integer", ""), "sound": prop("boolean", ""), "interrupt": prop("boolean", ""), "color": prop("string", "")}, "title"),
			run: func(ctx context.Context, p Principal, a map[string]any) (any, error) {
				in := notifIn(a, "alert")
				in.Source = p.Name
				return s.deliver(ctx, in)
			}},
		{Name: "notifications_list", Description: "Notification history.", InputSchema: obj(map[string]any{"unread": prop("boolean", "Only unread"), "limit": prop("integer", "")}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				f := store.NotifFilter{}
				f.Unread, _ = argBool(a, "unread")
				if l, ok := argInt(a, "limit"); ok {
					f.Limit = int(l)
				}
				return st.Notifications(ctx, f)
			}},
		{Name: "notifications_mark_read", Description: "Mark one (id) or all (id omitted) notifications read.", InputSchema: obj(map[string]any{"id": prop("integer", "")}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				id, _ := argInt(a, "id")
				err := st.MarkRead(ctx, id, true)
				s.bus.Publish("notification_read", map[string]any{"id": id, "read": true})
				return map[string]any{"ok": err == nil}, err
			}},
		{Name: "sidecard_get", Description: "Read the agent sidecard and its feed entries.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) { return s.sidecardPayload(ctx) }},
		{Name: "sidecard_set", Description: "Replace the agent sidecard shown on the TV dashboard.", InputSchema: obj(map[string]any{"headline": prop("string", ""), "body": prop("string", "Body lines"), "bullets": map[string]any{"type": "array", "items": prop("string", "")}, "rows": map[string]any{"type": "array", "items": obj(map[string]any{"key": prop("string", ""), "value": prop("string", "")})}, "accent": prop("string", "hex color"), "timestamp": prop("string", "Free-text time label")}),
			run: func(ctx context.Context, p Principal, a map[string]any) (any, error) {
				sc := store.Sidecard{Headline: argStr(a, "headline"), Body: argStr(a, "body"), Bullets: argStrs(a, "bullets"), Accent: argStr(a, "accent"), Timestamp: argStr(a, "timestamp"), Source: p.Name}
				if rows, ok := a["rows"].([]any); ok {
					for _, r := range rows {
						if m, ok := r.(map[string]any); ok {
							sc.Rows = append(sc.Rows, store.SidecardRow{Key: argStr(m, "key"), Value: argStr(m, "value")})
						}
					}
				}
				if err := s.SidecardSet(ctx, sc); err != nil {
					return nil, err
				}
				return s.sidecardPayload(ctx)
			}},
		{Name: "sidecard_append", Description: "Append a short entry to the sidecard feed (newest first, capped).", InputSchema: obj(map[string]any{"title": prop("string", ""), "body": prop("string", ""), "accent": prop("string", "")}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				if err := s.SidecardAppend(ctx, argStr(a, "title"), argStr(a, "body"), argStr(a, "accent")); err != nil {
					return nil, err
				}
				return s.sidecardPayload(ctx)
			}},
		{Name: "sidecard_clear", Description: "Clear the sidecard and its feed.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				if err := st.ClearSidecard(ctx); err != nil {
					return nil, err
				}
				p, err := s.sidecardPayload(ctx)
				s.bus.Publish("sidecard", p)
				return p, err
			}},
		{Name: "tv_status", Description: "TV power state, active app and watchdog status.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) { return s.TVStatus(ctx) }},
		{Name: "tv_input", Description: "Switch the TV input.", InputSchema: obj(map[string]any{"input": prop("string", "hdmi1 | hdmi2 | hdmi3 | hdmi4 | dtv (live TV) | av")}, "input"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				return map[string]any{"ok": true}, s.TVInput(ctx, argStr(a, "input"))
			}},
		{Name: "tv_launch", Description: "Launch a Roku app, optionally deep-linking content (YouTube 837 + video id, Netflix 12, Hulu 2285, Disney+ 291097, dev = Nova dashboard).", InputSchema: obj(map[string]any{"app_id": prop("string", ""), "content_id": prop("string", ""), "media_type": prop("string", "video | episode | movie | series")}, "app_id"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				return map[string]any{"ok": true}, s.TVLaunch(ctx, argStr(a, "app_id"), argStr(a, "content_id"), argStr(a, "media_type"))
			}},
		{Name: "tv_apps", Description: "Installed Roku apps with ids.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) { return s.ecp.Apps(ctx) }},
		{Name: "tv_key", Description: "Send a remote key: Home Back Select Up Down Left Right Play Rev Fwd Info VolumeUp VolumeDown VolumeMute PowerOn PowerOff.", InputSchema: obj(map[string]any{"key": prop("string", "")}, "key"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				return map[string]any{"ok": true}, s.TVKey(ctx, argStr(a, "key"))
			}},
		{Name: "tv_volume", Description: "Volume up/down/mute, optionally repeated.", InputSchema: obj(map[string]any{"direction": prop("string", "up | down | mute"), "steps": prop("integer", "1-20")}, "direction"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				key := map[string]string{"up": "VolumeUp", "down": "VolumeDown", "mute": "VolumeMute"}[strings.ToLower(argStr(a, "direction"))]
				if key == "" {
					return nil, fmt.Errorf("direction must be up, down or mute")
				}
				n, _ := argInt(a, "steps")
				if n < 1 {
					n = 1
				}
				if n > 20 {
					n = 20
				}
				for i := int64(0); i < n; i++ {
					if err := s.ecp.Keypress(ctx, key); err != nil {
						return nil, err
					}
					time.Sleep(150 * time.Millisecond)
				}
				return map[string]any{"ok": true, "steps": n}, nil
			}},
		{Name: "tv_power", Description: "Power the TV on/off/toggle.", InputSchema: obj(map[string]any{"state": prop("string", "on | off | toggle")}, "state"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				st, err := s.TVPower(ctx, strings.ToLower(argStr(a, "state")))
				return map[string]any{"power_mode": st}, err
			}},
		{Name: "tv_dashboard", Description: "Bring the Nova dashboard to the front.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				return map[string]any{"ok": true}, s.ecp.LaunchDev(ctx)
			}},
		{Name: "scripts_run", Description: "Run JavaScript in the Nova sandbox (tv.*, todos.*, notes.*, notifications.*, sidecard.*, schedule.*). Returns log and result.", InputSchema: obj(map[string]any{"source": prop("string", "JavaScript"), "timeout_s": prop("integer", "default 10")}, "source"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				t, _ := argInt(a, "timeout_s")
				return s.engine.Run(ctx, argStr(a, "source"), time.Duration(t)*time.Second, "mcp"), nil
			}},
		{Name: "scripts_list", Description: "Saved scripts.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) { return st.Scripts(ctx) }},
		{Name: "scripts_run_saved", Description: "Run a saved script by name.", InputSchema: obj(map[string]any{"name": prop("string", "")}, "name"),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				sc, err := st.GetScriptByName(ctx, argStr(a, "name"))
				if err != nil {
					return nil, err
				}
				res := s.engine.Run(ctx, sc.Source, 0, sc.Name)
				st.RecordScriptRun(ctx, sc.ID, summarize(res.OK, res.Error, res.Log))
				return res, nil
			}},
		{Name: "tv_mode", Description: "Switch the TV between the dashboard and plane mode (a full-screen live mirror of a web page such as kasuslive.com, with the agent sidecar overlaid). Omit mode to read the current one.", InputSchema: obj(map[string]any{"mode": prop("string", "plane | dashboard"), "mirror": prop("string", "Mirror name (default: the configured default)")}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				mode, _ := a["mode"].(string)
				if mode == "" {
					return s.currentMode(), nil
				}
				mirrorName, _ := a["mirror"].(string)
				m, mn, err := s.setTVMode(ctx, mode, mirrorName, false)
				if err != nil {
					return nil, err
				}
				return map[string]any{"ok": true, "mode": m, "mirror": mn}, nil
			}},
		{Name: "mirror_status", Description: "Plane-mode mirrors: browser state, frame age, errors, sidecar settings.", InputSchema: obj(map[string]any{}),
			run: func(ctx context.Context, _ Principal, a map[string]any) (any, error) {
				return map[string]any{"mirrors": s.mirrors.Status(), "plane": s.planeInfo()}, nil
			}},
		{Name: "mirror_restart", Description: "Restart a mirror's headless browser (admin).", InputSchema: obj(map[string]any{"name": prop("string", "Mirror name")}),
			run: func(ctx context.Context, p Principal, a map[string]any) (any, error) {
				if p.Role != store.RoleAdmin {
					return nil, errors.New("admin only")
				}
				name, _ := a["name"].(string)
				mi := s.mirrors.Get(name)
				if mi == nil {
					return nil, errors.New("no such mirror")
				}
				mi.Restart()
				return map[string]any{"ok": true, "mirror": mi.Site().Name}, nil
			}},
	}
}

func summarize(ok bool, errMsg string, log []string) string {
	s := "ok"
	if !ok {
		s = "error: " + errMsg
	}
	if len(log) > 0 {
		s += " | " + strings.Join(log, " / ")
	}
	return s
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// No server-initiated stream; clients fall back to plain POST.
		fail(w, 405, "SSE stream not offered; use POST")
		return
	case http.MethodDelete:
		w.WriteHeader(200)
		return
	case http.MethodPost:
	default:
		fail(w, 405, "method not allowed")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	body = []byte(strings.TrimSpace(string(body)))
	p := principalFrom(r.Context())
	var reqs []rpcReq
	batch := len(body) > 0 && body[0] == '['
	if batch {
		if err := json.Unmarshal(body, &reqs); err != nil {
			writeJSON(w, 400, rpcResp{JSONRPC: "2.0", Error: &rpcErr{-32700, "parse error"}})
			return
		}
	} else {
		var one rpcReq
		if err := json.Unmarshal(body, &one); err != nil {
			writeJSON(w, 400, rpcResp{JSONRPC: "2.0", Error: &rpcErr{-32700, "parse error"}})
			return
		}
		reqs = []rpcReq{one}
	}
	var out []rpcResp
	for _, rq := range reqs {
		if len(rq.ID) == 0 || string(rq.ID) == "null" {
			// notification: no response
			continue
		}
		out = append(out, s.mcpDispatch(r.Context(), p, rq))
	}
	if w.Header().Get("Mcp-Session-Id") == "" {
		if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
			w.Header().Set("Mcp-Session-Id", sid)
		} else {
			w.Header().Set("Mcp-Session-Id", "nova-"+time.Now().Format("20060102150405"))
		}
	}
	if len(out) == 0 {
		w.WriteHeader(202)
		return
	}
	if batch {
		writeJSON(w, 200, out)
		return
	}
	writeJSON(w, 200, out[0])
}

func (s *Server) mcpDispatch(ctx context.Context, p Principal, rq rpcReq) rpcResp {
	resp := rpcResp{JSONRPC: "2.0", ID: rq.ID}
	switch rq.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(rq.Params, &params)
		ver := params.ProtocolVersion
		if ver == "" {
			ver = "2025-06-18"
		}
		resp.Result = map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "nova", "version": s.version},
			"instructions":    "Nova controls a Roku TV dashboard. Use notify/alert to get the user's attention on the TV, sidecard_* for the persistent agent panel, todos_*/notes_* for lists, tv_* to switch inputs or launch apps.",
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		tools := s.mcpTools()
		list := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			list = append(list, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema})
		}
		resp.Result = map[string]any{"tools": list}
	case "tools/call":
		var params struct {
			Name string         `json:"name"`
			Args map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(rq.Params, &params); err != nil {
			resp.Error = &rpcErr{-32602, "invalid params"}
			return resp
		}
		if params.Args == nil {
			params.Args = map[string]any{}
		}
		var tool *mcpTool
		for _, t := range s.mcpTools() {
			if t.Name == params.Name {
				tt := t
				tool = &tt
				break
			}
		}
		if tool == nil {
			resp.Error = &rpcErr{-32602, "unknown tool " + params.Name}
			return resp
		}
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		val, err := tool.run(cctx, p, params.Args)
		if err != nil {
			resp.Result = map[string]any{"content": []map[string]any{{"type": "text", "text": err.Error()}}, "isError": true}
			return resp
		}
		b, _ := json.MarshalIndent(val, "", "  ")
		resp.Result = map[string]any{"content": []map[string]any{{"type": "text", "text": string(b)}}, "structuredContent": wrap(val)}
	case "resources/list":
		resp.Result = map[string]any{"resources": []any{}}
	case "prompts/list":
		resp.Result = map[string]any{"prompts": []any{}}
	default:
		resp.Error = &rpcErr{-32601, "method not found: " + rq.Method}
	}
	return resp
}

// wrap makes structuredContent always an object.
func wrap(v any) any {
	switch v.(type) {
	case map[string]any, nil:
		return v
	}
	b, _ := json.Marshal(v)
	var m map[string]any
	if json.Unmarshal(b, &m) == nil {
		return m
	}
	return map[string]any{"result": v}
}
