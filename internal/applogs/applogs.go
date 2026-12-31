// Package applogs passes the output of running apps from agents to browsers.
// Nothing is stored: Docker on each server keeps the logs, and an agent reads
// them only while somebody watches.
package applogs

import (
	"context"
	"crypto/rand"
	"net/http"
	"sync"
	"time"

	"github.com/hhhug000/harbour/internal/agentapi"
	"github.com/hhhug000/harbour/internal/apperr"
)

const (
	maxStreams = 50   // per server
	maxWaiting = 5000 // lines a slow browser may fall behind
	silence    = 20 * time.Second
)

type Hub struct {
	mu      sync.Mutex
	streams map[string]*stream
	changed chan struct{} // closed and replaced when a stream needs an agent
}

type stream struct {
	req     agentapi.LogRequest
	viewer  *Viewer
	claimed bool
	heard   time.Time
}

func NewHub() *Hub { return &Hub{streams: map[string]*stream{}, changed: make(chan struct{})} }

func (h *Hub) announce() {
	close(h.changed)
	h.changed = make(chan struct{})
}

// Viewer collects the lines of one app from all of its servers.
type Viewer struct {
	hub     *Hub
	appID   string
	tail    int
	nodes   map[string]string // node to stream ID
	lines   []Line
	skipped int
	Ready   chan struct{} // receives when there is something to Take
}

type Line struct {
	agentapi.AppLogLine
	NodeID string
}

func (h *Hub) View(appID string, tail int) *Viewer {
	return &Viewer{hub: h, appID: appID, tail: tail, nodes: map[string]string{}, Ready: make(chan struct{}, 1)}
}

// Watch adds streams for servers that are not watched yet.
func (v *Viewer) Watch(nodeIDs []string) error {
	h := v.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	added := false
	for _, node := range nodeIDs {
		if v.nodes[node] != "" {
			continue
		}
		busy := 0
		for _, s := range h.streams {
			if s.req.NodeID == node {
				busy++
			}
		}
		if busy >= maxStreams {
			return apperr.New(http.StatusTooManyRequests, "too many people are reading logs from this server")
		}
		id := rand.Text()
		h.streams[id] = &stream{req: agentapi.LogRequest{ID: id, NodeID: node, AppID: v.appID, Tail: v.tail}, viewer: v}
		v.nodes[node] = id
		added = true
	}
	if added {
		h.announce()
	}
	return nil
}

// Take returns the waiting lines and how many were dropped before them.
func (v *Viewer) Take() ([]Line, int) {
	v.hub.mu.Lock()
	defer v.hub.mu.Unlock()
	lines, skipped := v.lines, v.skipped
	v.lines, v.skipped = nil, 0
	return lines, skipped
}

func (v *Viewer) Close() {
	v.hub.mu.Lock()
	defer v.hub.mu.Unlock()
	for _, id := range v.nodes {
		delete(v.hub.streams, id)
	}
}

// Wait returns the streams a server should start, or nothing after a while.
func (h *Hub) Wait(ctx context.Context, nodeID string) []agentapi.LogRequest {
	timeout := time.After(agentapi.PollTimeout)
	for {
		h.mu.Lock()
		var out []agentapi.LogRequest
		for _, s := range h.streams {
			if s.req.NodeID != nodeID || (s.claimed && time.Since(s.heard) < silence) {
				continue
			}
			s.claimed, s.heard = true, time.Now()
			out = append(out, s.req)
		}
		changed := h.changed
		h.mu.Unlock()
		if len(out) > 0 {
			return out
		}
		select {
		case <-ctx.Done():
			return nil
		case <-timeout:
			return nil
		case <-changed:
		case <-time.After(silence / 2): // an agent may have died with a stream
		}
	}
}

// Push delivers lines. It returns false when nobody is watching any more.
func (h *Hub) Push(nodeID, id string, b agentapi.LogBatch) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.streams[id]
	if s == nil || s.req.NodeID != nodeID {
		return false
	}
	s.heard = time.Now()
	v := s.viewer
	v.skipped += b.Skipped
	for _, l := range b.Lines {
		v.lines = append(v.lines, Line{l, nodeID})
		if l.At.After(s.req.Since) {
			s.req.Since = l.At // where a replacement agent carries on
		}
	}
	if over := len(v.lines) - maxWaiting; over > 0 {
		v.lines = append([]Line(nil), v.lines[over:]...)
		v.skipped += over
	}
	if len(b.Lines) > 0 || b.Skipped > 0 {
		select {
		case v.Ready <- struct{}{}:
		default:
		}
	}
	return true
}
