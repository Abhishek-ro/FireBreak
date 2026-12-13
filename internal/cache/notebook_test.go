package cache

import "testing"

func TestNotebookNewKeyStartsAtOne(t *testing.T) {
	n := NewNotebook(4)
	n.Hit("a")
	if got := n.Count("a"); got != 1 {
		t.Fatalf("Count(a) = %d, want 1", got)
	}
}

func TestNotebookExistingKeyIncrements(t *testing.T) {
	n := NewNotebook(4)
	n.Hit("a")
	n.Hit("a")
	n.Hit("a")
	if got := n.Count("a"); got != 3 {
		t.Fatalf("Count(a) = %d, want 3", got)
	}
}

func TestNotebookEvictsLowestOnFullWithOvercount(t *testing.T) {
	n := NewNotebook(2)
	n.Hit("a")
	n.Hit("a")
	n.Hit("a")
	n.Hit("b")
	if n.Len() != 2 {
		t.Fatalf("Len() = %d, want 2", n.Len())
	}
	n.Hit("c")
	if n.Count("b") != 0 {
		t.Fatalf("b should have been evicted (lowest count), still present with count %d", n.Count("b"))
	}
	if got := n.Count("c"); got != 2 {
		t.Fatalf("Count(c) = %d, want 2 (evicted line's count 1, plus 1)", got)
	}
	if got := n.Count("a"); got != 3 {
		t.Fatalf("Count(a) = %d, want 3 (untouched)", got)
	}
}

func TestNotebookHalve(t *testing.T) {
	n := NewNotebook(4)
	for i := 0; i < 8; i++ {
		n.Hit("a")
	}
	for i := 0; i < 4; i++ {
		n.Hit("b")
	}
	n.Halve()
	if got := n.Count("a"); got != 4 {
		t.Fatalf("Count(a) after halve = %d, want 4", got)
	}
	if got := n.Count("b"); got != 2 {
		t.Fatalf("Count(b) after halve = %d, want 2", got)
	}
}

func TestNotebookHotSet(t *testing.T) {
	n := NewNotebook(4)
	for i := 0; i < 10; i++ {
		n.Hit("hot")
	}
	n.Hit("cold")
	hot := n.HotSet(0.5, 20)
	if len(hot) != 1 || hot[0] != "hot" {
		t.Fatalf("HotSet(0.5, 20) = %v, want [hot]", hot)
	}
}

func TestNotebookHotSetEmptyWhenNothingMeetsShare(t *testing.T) {
	n := NewNotebook(4)
	n.Hit("a")
	n.Hit("b")
	if hot := n.HotSet(0.5, 100); hot != nil {
		t.Fatalf("HotSet = %v, want nil", hot)
	}
}

func TestNotebookHotSetZeroTotal(t *testing.T) {
	n := NewNotebook(4)
	n.Hit("a")
	if hot := n.HotSet(0.05, 0); hot != nil {
		t.Fatalf("HotSet with zero total = %v, want nil", hot)
	}
}
