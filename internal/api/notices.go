package api

import "sync"

// Notice says something outside the runs' event log changed, such as a
// project's chief of staff conversation. It goes out on /api/events as an
// event named "notice", without an id: a client that misses one, while
// reconnecting, reloads what it shows instead.
type Notice struct {
	Type    string `json:"type"`
	Project string `json:"project,omitempty"`
	// Topic narrows it within the project, such as one chief of staff
	// conversation.
	Topic string `json:"topic,omitempty"`
}

// NoticeChief: the project's chief of staff conversation changed.
const NoticeChief = "chief"

// Notify sends a notice to every open event stream. It doesn't block:
// notices a stream hasn't sent yet are merged, so a burst of the same one
// (an answer arriving word by word) goes out once per poll.
func (s *Server) Notify(n Notice) { s.notices.send(n) }

// notifier hands notices to the open streams.
type notifier struct {
	mu   sync.Mutex
	subs map[*noticeSub]struct{}
}

// noticeSub is one stream's notices not yet sent.
type noticeSub struct {
	mu      sync.Mutex
	pending []Notice
}

func newNotifier() *notifier { return &notifier{subs: map[*noticeSub]struct{}{}} }

func (n *notifier) subscribe() (*noticeSub, func()) {
	sub := &noticeSub{}
	n.mu.Lock()
	n.subs[sub] = struct{}{}
	n.mu.Unlock()
	return sub, func() {
		n.mu.Lock()
		delete(n.subs, sub)
		n.mu.Unlock()
	}
}

func (n *notifier) send(notice Notice) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for sub := range n.subs {
		sub.add(notice)
	}
}

func (s *noticeSub) add(n Notice) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.pending {
		if p == n {
			return
		}
	}
	s.pending = append(s.pending, n)
}

// take returns the notices waiting, and forgets them.
func (s *noticeSub) take() []Notice {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.pending
	s.pending = nil
	return out
}
