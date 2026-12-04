package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestItemsLifecycle(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	lists, err := s.Lists(ctx)
	if err != nil || len(lists) != 1 || lists[0].Name != "Today" {
		t.Fatalf("default list: %v %v", lists, err)
	}
	title := "Buy milk"
	due := time.Date(2026, 12, 5, 18, 0, 0, 0, time.UTC)
	it, err := s.CreateItem(ctx, ItemInput{Title: &title, Tags: &[]string{"home", "#errand"}, DueAt: &due})
	if err != nil {
		t.Fatal(err)
	}
	if len(it.Tags) != 2 || it.Tags[1] != "errand" || it.DueAt == nil || !it.DueAt.Equal(due) {
		t.Errorf("created item: %+v", it)
	}
	it, err = s.ToggleItem(ctx, it.ID)
	if err != nil || !it.Done || it.DoneAt == nil {
		t.Fatalf("toggle: %+v %v", it, err)
	}
	done := false
	open, err := s.Items(ctx, ItemFilter{Done: &done})
	if err != nil || len(open) != 0 {
		t.Fatalf("open items: %v %v", open, err)
	}
	tagged, err := s.Items(ctx, ItemFilter{Tag: "errand"})
	if err != nil || len(tagged) != 1 {
		t.Fatalf("tag filter: %v %v", tagged, err)
	}
	if _, err := s.UpdateItem(ctx, it.ID, ItemInput{ClearDue: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.GetItem(ctx, it.ID); got.DueAt != nil {
		t.Error("clear_due did not clear")
	}
	empty := "  "
	if _, err := s.CreateItem(ctx, ItemInput{Title: &empty}); err == nil {
		t.Error("blank title accepted")
	}
	n, err := s.ClearDone(ctx, lists[0].ID)
	if err != nil || n != 1 {
		t.Fatalf("clear done: %d %v", n, err)
	}
	if _, err := s.GetItem(ctx, it.ID); err != ErrNotFound {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestListsAndNotes(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	l, err := s.CreateList(ctx, "Projects", "#4C8DFF")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReorderLists(ctx, []int64{l.ID, 1}); err != nil {
		t.Fatal(err)
	}
	lists, _ := s.Lists(ctx)
	if lists[0].ID != l.ID {
		t.Errorf("reorder: %v", lists)
	}
	if err := s.DeleteList(ctx, l.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteList(ctx, l.ID); err != ErrNotFound {
		t.Errorf("double delete: %v", err)
	}
	body := "mlm / see router"
	pinned := true
	n, err := s.CreateNote(ctx, NoteInput{Body: &body, Pinned: &pinned})
	if err != nil || !n.Pinned {
		t.Fatalf("note: %+v %v", n, err)
	}
	if err := s.SetKV(ctx, "quicktext", "hello"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetKV(ctx, "quicktext"); v != "hello" {
		t.Errorf("kv: %q", v)
	}
}
