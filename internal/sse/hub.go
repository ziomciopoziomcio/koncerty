package sse

import (
	"encoding/json"
	"sync"

	"koncerty/internal/schedule"
)

// Client represents a connected SSE subscriber for a concert stream.
type Client struct {
	Slug         string
	IncludeNotes bool
	Ch           chan []byte
}

// Hub manages per-concert SSE subscribers and broadcasts schedule snapshots.
type Hub struct {
	mu      sync.RWMutex
	clients map[string]map[*Client]struct{}
}

// NewHub initializes a new SSE Hub.
func NewHub() *Hub {
	return &Hub{
		clients: make(map[string]map[*Client]struct{}),
	}
}

// Subscribe registers a new SSE client for the given concert slug.
func (h *Hub) Subscribe(slug string, includeNotes bool) *Client {
	c := &Client{
		Slug:         slug,
		IncludeNotes: includeNotes,
		Ch:           make(chan []byte, 16),
	}
	h.mu.Lock()
	if h.clients[slug] == nil {
		h.clients[slug] = make(map[*Client]struct{})
	}
	h.clients[slug][c] = struct{}{}
	h.mu.Unlock()
	return c
}

// Unsubscribe removes a client and closes its channel.
func (h *Hub) Unsubscribe(c *Client) {
	h.mu.Lock()
	if set, ok := h.clients[c.Slug]; ok {
		if _, exists := set[c]; exists {
			delete(set, c)
			close(c.Ch)
		}
		if len(set) == 0 {
			delete(h.clients, c.Slug)
		}
	}
	h.mu.Unlock()
}

// ActiveSlugs returns all concert slugs that currently have at least one connected SSE client.
func (h *Hub) ActiveSlugs() []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	slugs := make([]string, 0, len(h.clients))
	for slug, set := range h.clients {
		if len(set) > 0 {
			slugs = append(slugs, slug)
		}
	}
	return slugs
}

// Broadcast sends the updated schedule snapshot to all subscribers for the concert slug.
func (h *Hub) Broadcast(slug string, snap schedule.Snapshot) {
	h.mu.RLock()
	set := h.clients[slug]
	if len(set) == 0 {
		h.mu.RUnlock()
		return
	}
	targets := make([]*Client, 0, len(set))
	needNotes := false
	needPublic := false
	for c := range set {
		targets = append(targets, c)
		if c.IncludeNotes {
			needNotes = true
		} else {
			needPublic = true
		}
	}
	h.mu.RUnlock()

	var notesJSON, publicJSON []byte
	if needNotes {
		notesJSON, _ = json.Marshal(snap)
	}
	if needPublic {
		publicJSON, _ = json.Marshal(snap.PublicCopy())
	}

	for _, c := range targets {
		payload := publicJSON
		if c.IncludeNotes {
			payload = notesJSON
		}
		select {
		case c.Ch <- payload:
		default:
			// Drop oldest queued message if client is slow, then push latest state.
			select {
			case <-c.Ch:
			default:
			}
			select {
			case c.Ch <- payload:
			default:
			}
		}
	}
}
