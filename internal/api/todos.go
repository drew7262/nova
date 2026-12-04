package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"nova/internal/store"
)

// ---- lists ----

func (s *Server) handleLists(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ls, err := s.store.Lists(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"lists": ls})
}

func (s *Server) handleCreateList(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	l, err := s.store.CreateList(ctx, in.Name, in.Color)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 201, l)
}

func (s *Server) handleGetList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	l, err := s.store.GetList(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, l)
}

func (s *Server) handleUpdateList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var in struct {
		Name  *string `json:"name"`
		Color *string `json:"color"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	l, err := s.store.UpdateList(ctx, id, in.Name, in.Color)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, l)
}

func (s *Server) handleDeleteList(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteList(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) handleReorderLists(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.ReorderLists(ctx, in.IDs); err != nil {
		failErr(w, err)
		return
	}
	s.handleLists(w, r)
}

// ---- items ----

func parseFilter(r *http.Request) (store.ItemFilter, error) {
	q := r.URL.Query()
	var f store.ItemFilter
	if v := q.Get("list_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return f, err
		}
		f.ListID = &id
	}
	if v := q.Get("done"); v != "" {
		b := v == "true" || v == "1"
		f.Done = &b
	}
	f.Tag = q.Get("tag")
	f.Search = q.Get("q")
	if v := q.Get("due_before"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return f, err
		}
		f.DueBefore = &t
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return f, err
		}
		f.Limit = n
	}
	return f, nil
}

func (s *Server) handleItems(w http.ResponseWriter, r *http.Request) {
	f, err := parseFilter(r)
	if err != nil {
		fail(w, 400, "bad filter: "+err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	items, err := s.store.Items(ctx, f)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleListItems(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	f, err := parseFilter(r)
	if err != nil {
		fail(w, 400, "bad filter: "+err.Error())
		return
	}
	f.ListID = &id
	ctx, cancel := s.ctx(r)
	defer cancel()
	if _, err := s.store.GetList(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	items, err := s.store.Items(ctx, f)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"items": items})
}

func (s *Server) handleCreateItem(w http.ResponseWriter, r *http.Request) {
	var in store.ItemInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	it, err := s.store.CreateItem(ctx, in)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 201, it)
}

func (s *Server) handleCreateListItem(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var in store.ItemInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	in.ListID = &id
	ctx, cancel := s.ctx(r)
	defer cancel()
	it, err := s.store.CreateItem(ctx, in)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 201, it)
}

func (s *Server) handleGetItem(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	it, err := s.store.GetItem(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) handleUpdateItem(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var in store.ItemInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	it, err := s.store.UpdateItem(ctx, id, in)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) handleDeleteItem(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteItem(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) handleToggleItem(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	it, err := s.store.ToggleItem(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) setDone(done bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r, "id")
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		ctx, cancel := s.ctx(r)
		defer cancel()
		d := done
		it, err := s.store.UpdateItem(ctx, id, store.ItemInput{Done: &d})
		if err != nil {
			failErr(w, err)
			return
		}
		writeJSON(w, 200, it)
	}
}

func (s *Server) handleCompleteItem(w http.ResponseWriter, r *http.Request)   { s.setDone(true)(w, r) }
func (s *Server) handleUncompleteItem(w http.ResponseWriter, r *http.Request) { s.setDone(false)(w, r) }

func (s *Server) handleReorderItems(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []int64 `json:"ids"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.ReorderItems(ctx, in.IDs); err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleClearDone(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	n, err := s.store.ClearDone(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": n})
}

func (s *Server) handleTags(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	tags, err := s.store.Tags(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"tags": tags})
}

// ---- notes ----

func (s *Server) handleNotes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	ns, err := s.store.Notes(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"notes": ns})
}

func (s *Server) handleCreateNote(w http.ResponseWriter, r *http.Request) {
	var in store.NoteInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	n, err := s.store.CreateNote(ctx, in)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 201, n)
}

func (s *Server) handleGetNote(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	n, err := s.store.GetNote(ctx, id)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, n)
}

func (s *Server) handleUpdateNote(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	var in store.NoteInput
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	n, err := s.store.UpdateNote(ctx, id, in)
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, n)
}

func (s *Server) handleDeleteNote(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.DeleteNote(ctx, id); err != nil {
		failErr(w, err)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) handleGetQuickText(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.ctx(r)
	defer cancel()
	v, err := s.store.GetKV(ctx, "quicktext")
	if err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"text": v})
}

func (s *Server) handlePutQuickText(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ctx, cancel := s.ctx(r)
	defer cancel()
	if err := s.store.SetKV(ctx, "quicktext", strings.TrimRight(in.Text, "\n")); err != nil {
		failErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"text": in.Text})
}
