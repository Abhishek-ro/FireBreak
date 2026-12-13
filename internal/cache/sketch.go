package cache

import "firebreak/internal/hash"

const sketchRows = 4
const sketchMinWidth = 64

type Sketch struct {
	width uint32
	table [sketchRows][]uint16
	adds  int
	reset int
}

func NewSketch(capacity int) *Sketch {
	if capacity < 1 {
		capacity = 1
	}
	width := nextPowerOfTwo(capacity)
	if width < sketchMinWidth {
		width = sketchMinWidth
	}
	s := &Sketch{
		width: width,
		reset: capacity * 10,
	}
	for i := range s.table {
		s.table[i] = make([]uint16, width)
	}
	return s
}

func nextPowerOfTwo(n int) uint32 {
	p := uint32(1)
	for int(p) < n {
		p <<= 1
	}
	return p
}

func (s *Sketch) positions(key string) [sketchRows]uint32 {
	h := hash.Sum(key)
	h1 := uint32(h)
	h2 := uint32(h >> 32)
	mask := s.width - 1
	var pos [sketchRows]uint32
	for i := range pos {
		pos[i] = (h1 + uint32(i)*h2) & mask
	}
	return pos
}

func (s *Sketch) Add(key string) {
	pos := s.positions(key)
	for i, p := range pos {
		if s.table[i][p] < ^uint16(0) {
			s.table[i][p]++
		}
	}
	s.adds++
	if s.adds >= s.reset {
		s.halve()
		s.adds = 0
	}
}

func (s *Sketch) Estimate(key string) uint16 {
	pos := s.positions(key)
	min := s.table[0][pos[0]]
	for i := 1; i < sketchRows; i++ {
		if v := s.table[i][pos[i]]; v < min {
			min = v
		}
	}
	return min
}

func (s *Sketch) halve() {
	for i := range s.table {
		for j := range s.table[i] {
			s.table[i][j] >>= 1
		}
	}
}
