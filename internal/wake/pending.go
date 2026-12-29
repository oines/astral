package wake

func (s *Service) Pending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.flows {
		if f.Inflight != nil || f.Flood || len(f.Buffer) > 0 {
			return true
		}
	}
	return false
}
