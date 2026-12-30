package ops

// Checks returns the number of the outcomes of context checks that the store keeps.
func (s *Store) Checks() int {
	s.checksMu.Lock()
	defer s.checksMu.Unlock()
	return len(s.checks)
}
