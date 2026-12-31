package traffic

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"math/bits"
)

// A Sketch estimates how many different things it has seen, and forgets which ones (HyperLogLog). It is usually less than
// 4% off, and exact enough for few. Sketches of different times can be put together.
type Sketch struct{ cells []uint8 }

const cells = 1024 // a power of two

// Add takes in a hash.
func (s *Sketch) Add(hash uint64) {
	if s.cells == nil {
		s.cells = make([]uint8, cells)
	}
	at := hash % cells
	s.cells[at] = max(s.cells[at], uint8(bits.LeadingZeros64(hash/cells|1)-9)) // the ten highest bits are always 0 now
}

func (s *Sketch) Merge(other Sketch) {
	if other.cells == nil {
		return
	}
	if s.cells == nil {
		s.cells = make([]uint8, cells)
	}
	for i, value := range other.cells {
		s.cells[i] = max(s.cells[i], value)
	}
}

func (s Sketch) Estimate() int64 {
	sum, empty := 0.0, 0
	for _, value := range s.cells {
		sum += math.Ldexp(1, -int(value))
		if value == 0 {
			empty++
		}
	}
	if s.cells == nil {
		return 0
	}
	guess := 0.7213 / (1 + 1.079/cells) * cells * cells / sum
	if guess <= 2.5*cells && empty > 0 {
		guess = cells * math.Log(cells/float64(empty))
	}
	return int64(math.Round(guess))
}

// Bytes is empty for an empty one, and short for a small one.
func (s Sketch) Bytes() []byte {
	short := []byte{}
	for i, value := range s.cells {
		if value > 0 {
			short = append(short, byte(i>>8), byte(i), value)
		}
	}
	if len(short) >= cells {
		return s.cells
	}
	return short
}

var errBadSketch = errors.New("This is no sketch")

func ReadSketch(raw []byte) (s Sketch, err error) {
	switch {
	case len(raw) == 0:
		return s, nil
	case len(raw) == cells:
		s.cells = append([]uint8{}, raw...)
	case len(raw) < cells && len(raw)%3 == 0:
		s.cells = make([]uint8, cells)
		for ; len(raw) > 0; raw = raw[3:] {
			at := int(raw[0])<<8 | int(raw[1])
			if at >= cells {
				return Sketch{}, errBadSketch
			}
			s.cells[at] = raw[2]
		}
	default:
		return s, errBadSketch
	}
	for _, value := range s.cells {
		if value > 64 {
			return Sketch{}, errBadSketch
		}
	}
	return s, nil
}

func (s Sketch) MarshalJSON() ([]byte, error) {
	return json.Marshal(base64.StdEncoding.EncodeToString(s.Bytes()))
}

func (s *Sketch) UnmarshalJSON(text []byte) error {
	var raw []byte
	err := json.Unmarshal(text, &raw)
	if err == nil {
		*s, err = ReadSketch(raw)
	}
	return err
}
