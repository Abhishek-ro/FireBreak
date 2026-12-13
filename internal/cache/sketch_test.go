package cache

import "testing"

func TestSketchEstimateGrowsWithAdds(t *testing.T) {
	s := NewSketch(16)
	if got := s.Estimate("a"); got != 0 {
		t.Fatalf("new key estimate = %d, want 0", got)
	}
	for i := 0; i < 5; i++ {
		s.Add("a")
	}
	if got := s.Estimate("a"); got != 5 {
		t.Fatalf("estimate after 5 adds = %d, want 5", got)
	}
}

func TestSketchKeysDoNotInterfere(t *testing.T) {
	s := NewSketch(16)
	for i := 0; i < 10; i++ {
		s.Add("hot")
	}
	s.Add("cold")
	if got := s.Estimate("cold"); got < 1 {
		t.Fatalf("cold estimate = %d, want at least 1", got)
	}
	if got := s.Estimate("hot"); got < 10 {
		t.Fatalf("hot estimate = %d, want at least 10", got)
	}
}

func TestSketchHalvesAfterReset(t *testing.T) {
	s := NewSketch(4)
	before := s.reset
	for i := 0; i < before; i++ {
		s.Add("k")
	}
	got := s.Estimate("k")
	if got == 0 {
		t.Fatal("estimate should not be zero right after the halving point")
	}
	if got >= uint16(before) {
		t.Fatalf("estimate = %d, want it to have been halved below %d", got, before)
	}
	if s.adds != 0 {
		t.Fatalf("adds counter = %d, want 0 right after a halving", s.adds)
	}
}

func TestSketchWidthIsPowerOfTwo(t *testing.T) {
	cases := map[int]uint32{1: 64, 2: 64, 3: 64, 5: 64, 100: 128, 2500: 4096}
	for capacity, want := range cases {
		s := NewSketch(capacity)
		if s.width != want {
			t.Errorf("NewSketch(%d).width = %d, want %d", capacity, s.width, want)
		}
	}
}
