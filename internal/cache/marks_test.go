package cache

import (
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

func TestNewMarksRejectsBadCapacity(t *testing.T) {
	for _, c := range []int{0, -1} {
		if _, err := NewMarks(c); err == nil {
			t.Fatalf("NewMarks(%d): expected an error", c)
		}
	}
}

func TestMarkIsUntrustedUntilItsEnd(t *testing.T) {
	m, _ := NewMarks(4)
	m.Mark("k", t0.Add(time.Second))
	if !m.Untrusted("k", t0) {
		t.Fatal("key should be untrusted right after the mark")
	}
	if !m.Untrusted("k", t0.Add(time.Second-time.Nanosecond)) {
		t.Fatal("key should be untrusted just before the end")
	}
	if m.Untrusted("k", t0.Add(time.Second)) {
		t.Fatal("key should be trusted at the end time")
	}
}

func TestUnmarkedKeyIsTrusted(t *testing.T) {
	m, _ := NewMarks(4)
	if m.Untrusted("nobody", t0) {
		t.Fatal("a key that was never marked must be trusted")
	}
}

func TestExpiredMarkIsRemovedWhenAsked(t *testing.T) {
	m, _ := NewMarks(4)
	m.Mark("k", t0.Add(time.Second))
	if m.Len() != 1 {
		t.Fatalf("Len = %d, want 1", m.Len())
	}
	m.Untrusted("k", t0.Add(2*time.Second))
	if m.Len() != 0 {
		t.Fatalf("Len = %d after lazy removal, want 0", m.Len())
	}
}

func TestExpiredMarkIsNotRemovedUntilAsked(t *testing.T) {
	m, _ := NewMarks(4)
	m.Mark("k", t0.Add(time.Second))
	m.Untrusted("other", t0.Add(time.Hour))
	if m.Len() != 1 {
		t.Fatalf("Len = %d, want 1: only the asked key is cleaned", m.Len())
	}
}

func TestFullMarksDropTheOldest(t *testing.T) {
	m, _ := NewMarks(3)
	for i := 0; i < 3; i++ {
		m.Mark(fmt.Sprintf("k%d", i), t0.Add(time.Duration(i+1)*time.Second))
	}
	m.Mark("k3", t0.Add(4*time.Second))
	if m.Len() != 3 {
		t.Fatalf("Len = %d, want 3", m.Len())
	}
	if m.Untrusted("k0", t0) {
		t.Fatal("the oldest mark should have been dropped")
	}
	for _, k := range []string{"k1", "k2", "k3"} {
		if !m.Untrusted(k, t0) {
			t.Fatalf("%s should still be marked", k)
		}
	}
}

func TestMarkingTwiceMovesItToTheFrontAndExtendsIt(t *testing.T) {
	m, _ := NewMarks(2)
	m.Mark("a", t0.Add(1*time.Second))
	m.Mark("b", t0.Add(2*time.Second))
	m.Mark("a", t0.Add(3*time.Second))
	if m.Len() != 2 {
		t.Fatalf("Len = %d, want 2: a second mark must not add a second entry", m.Len())
	}
	m.Mark("c", t0.Add(4*time.Second))
	if m.Untrusted("b", t0) {
		t.Fatal("b is now the oldest and should have been dropped")
	}
	if !m.Untrusted("a", t0.Add(2500*time.Millisecond)) {
		t.Fatal("a should have the extended end time")
	}
	if !m.Untrusted("c", t0) {
		t.Fatal("c should be marked")
	}
}

func TestMarksNeverGrowPastTheCap(t *testing.T) {
	m, _ := NewMarks(10)
	for i := 0; i < 1000; i++ {
		m.Mark(fmt.Sprintf("k%d", i), t0.Add(time.Duration(i)*time.Millisecond))
		if m.Len() > 10 {
			t.Fatalf("Len = %d after %d marks, cap is 10", m.Len(), i+1)
		}
	}
}
