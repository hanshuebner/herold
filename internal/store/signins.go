package store

import "sync"

// SignIns tells the holders of open sign-ins and started flows that an
// account's sign-ins ended (re #642). A backend calls End after it has
// committed a write that ends them: a new password, a disabled account, a
// gain in rights, or the removal of the account. The record lives in
// process memory and covers writers inside this server process; package
// signin also compares the account row for other writers.
//
// The zero value is ready to use.
type SignIns struct {
	mu      sync.Mutex
	seq     uint64
	ended   map[PrincipalID]uint64
	watches map[PrincipalID]map[*signInWatch]struct{}
}

type signInWatch struct{ onEnd func() }

// Mark returns a point in the sequence of ends. Take it before checking a
// credential, and an end that happens during the check counts.
func (s *SignIns) Mark() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

// EndedSince reports whether pid's sign-ins ended after mark.
func (s *SignIns) EndedSince(pid PrincipalID, mark uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ended[pid] > mark
}

// End ends pid's sign-ins and runs the callbacks watching them, each on its
// own goroutine so that a slow connection does not hold up the writer.
func (s *SignIns) End(pid PrincipalID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	if s.ended == nil {
		s.ended = map[PrincipalID]uint64{}
	}
	s.ended[pid] = s.seq
	for w := range s.watches[pid] {
		go w.onEnd()
	}
	delete(s.watches, pid)
}

// OnEnd runs onEnd once when pid's sign-ins end, at once if they already
// did after mark. The returned function drops the watch.
func (s *SignIns) OnEnd(pid PrincipalID, mark uint64, onEnd func()) (stop func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended[pid] > mark {
		go onEnd()
		return func() {}
	}
	w := &signInWatch{onEnd: onEnd}
	if s.watches == nil {
		s.watches = map[PrincipalID]map[*signInWatch]struct{}{}
	}
	if s.watches[pid] == nil {
		s.watches[pid] = map[*signInWatch]struct{}{}
	}
	s.watches[pid][w] = struct{}{}
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.watches[pid], w)
		if len(s.watches[pid]) == 0 {
			delete(s.watches, pid)
		}
	}
}

// EndsSignIns reports whether rewriting the account row before as after
// ends the account's sign-ins.
func EndsSignIns(before, after Principal) bool {
	return before.PasswordHash != after.PasswordHash ||
		after.Flags&^before.Flags&(PrincipalFlagDisabled|SuperAdminFlags) != 0
}
