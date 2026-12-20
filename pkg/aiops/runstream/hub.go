/*
Copyright 2026 The Pixiu Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package runstream provides an in-process event hub for live inspection
// execution progress. Events are keyed by diagnostic report id so clients can
// subscribe to an execution instance and receive both buffered events and
// newly emitted ones.
package runstream

import (
	"sync"
	"time"

	"github.com/caoyingjunz/pixiu/pkg/types"
)

const (
	defaultTTL       = 5 * time.Minute
	defaultMaxEvents = 4000
	subscriberBuffer = 512
)

type streamState struct {
	mu     sync.Mutex
	events []*types.AiopsStreamEvent
	subs   map[chan *types.AiopsStreamEvent]struct{}
	done   bool
}

// Hub stores per-report event streams and broadcasts new events to live
// subscribers.
type Hub struct {
	mu        sync.Mutex
	streams   map[int64]*streamState
	ttl       time.Duration
	maxEvents int
}

// Subscription is a snapshot of a stream: buffered replay events plus a live
// channel when the stream is still running.
type Subscription struct {
	Replay []*types.AiopsStreamEvent
	Events <-chan *types.AiopsStreamEvent
	Done   bool
	Cancel func()
}

// NewHub creates a Hub with the given completed-stream retention and event
// buffer cap. Non-positive values fall back to defaults.
func NewHub(ttl time.Duration, maxEvents int) *Hub {
	if ttl <= 0 {
		ttl = defaultTTL
	}
	if maxEvents <= 0 {
		maxEvents = defaultMaxEvents
	}
	return &Hub{
		streams:   make(map[int64]*streamState),
		ttl:       ttl,
		maxEvents: maxEvents,
	}
}

var defaultHub = NewHub(defaultTTL, defaultMaxEvents)

// Start creates (or replaces) an active stream for the report id.
func Start(reportID int64) { defaultHub.Start(reportID) }

// Publish appends an event to the report stream and notifies subscribers.
func Publish(reportID int64, ev *types.AiopsStreamEvent) { defaultHub.Publish(reportID, ev) }

// Finish closes the report stream and schedules cleanup after the TTL.
func Finish(reportID int64) { defaultHub.Finish(reportID) }

// Subscribe returns a snapshot of the report stream, or nil when none exists.
func Subscribe(reportID int64) *Subscription { return defaultHub.Subscribe(reportID) }

func (h *Hub) Start(reportID int64) {
	if reportID <= 0 {
		return
	}
	h.mu.Lock()
	old := h.streams[reportID]
	st := &streamState{subs: make(map[chan *types.AiopsStreamEvent]struct{})}
	h.streams[reportID] = st
	h.mu.Unlock()
	if old != nil {
		old.closeSubscribers()
	}
}

func (s *streamState) closeSubscribers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done {
		return
	}
	s.done = true
	for ch := range s.subs {
		close(ch)
	}
	s.subs = make(map[chan *types.AiopsStreamEvent]struct{})
}

func (h *Hub) Publish(reportID int64, ev *types.AiopsStreamEvent) {
	if reportID <= 0 || ev == nil {
		return
	}
	h.mu.Lock()
	st := h.streams[reportID]
	if st == nil {
		st = &streamState{subs: make(map[chan *types.AiopsStreamEvent]struct{})}
		h.streams[reportID] = st
	}
	h.mu.Unlock()

	st.mu.Lock()
	defer st.mu.Unlock()
	if st.done {
		return
	}
	st.events = append(st.events, ev)
	if len(st.events) > h.maxEvents {
		excess := len(st.events) - h.maxEvents
		trimmed := make([]*types.AiopsStreamEvent, h.maxEvents)
		copy(trimmed, st.events[excess:])
		st.events = trimmed
	}
	for ch := range st.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (h *Hub) Finish(reportID int64) {
	if reportID <= 0 {
		return
	}
	h.mu.Lock()
	st := h.streams[reportID]
	h.mu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	if st.done {
		st.mu.Unlock()
		return
	}
	st.done = true
	for ch := range st.subs {
		close(ch)
	}
	st.subs = make(map[chan *types.AiopsStreamEvent]struct{})
	st.mu.Unlock()

	time.AfterFunc(h.ttl, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		current := h.streams[reportID]
		if current != st {
			return
		}
		st.mu.Lock()
		removable := st.done && len(st.subs) == 0
		st.mu.Unlock()
		if removable {
			delete(h.streams, reportID)
		}
	})
}

func (h *Hub) Subscribe(reportID int64) *Subscription {
	if reportID <= 0 {
		return nil
	}
	h.mu.Lock()
	st := h.streams[reportID]
	h.mu.Unlock()
	if st == nil {
		return nil
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	replay := make([]*types.AiopsStreamEvent, len(st.events))
	copy(replay, st.events)
	if st.done {
		return &Subscription{Replay: replay, Done: true, Cancel: func() {}}
	}
	ch := make(chan *types.AiopsStreamEvent, subscriberBuffer)
	st.subs[ch] = struct{}{}
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			st.mu.Lock()
			delete(st.subs, ch)
			st.mu.Unlock()
		})
	}
	return &Subscription{
		Replay: replay,
		Events: ch,
		Done:   false,
		Cancel: cancel,
	}
}
