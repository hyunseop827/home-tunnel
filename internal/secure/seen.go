package secure

// memory is how many packet numbers seen remembers. Packets can arrive in the wrong order, but one that
// is this late is not needed any more.
const memory = 8192

// seen remembers which packet numbers have arrived.
type seen struct {
	highest uint64
	bits    [memory / 64]uint64 // one bit for each of the last numbers. Number n is at bit n%memory
}

func (s *seen) at(number uint64) (word *uint64, bit uint64) {
	n := number % memory
	return &s.bits[n/64], 1 << (n % 64)
}

// add notes that number has arrived. It returns false if it arrived before, or if it is too old to know.
func (s *seen) add(number uint64) bool {
	if number+memory <= s.highest {
		return false
	}
	if number > s.highest {
		for n := number; n > s.highest && n+memory > number; n-- { // these numbers use the places of old ones
			word, bit := s.at(n)
			*word &^= bit
		}
		s.highest = number
	}
	word, bit := s.at(number)
	if *word&bit != 0 {
		return false
	}
	*word |= bit
	return true
}
