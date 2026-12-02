package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/vynxc/tailconnect/internal/link"
	"github.com/vynxc/tailconnect/internal/paircode"
	"github.com/vynxc/tailconnect/internal/protocol"
)

const primaryPeer = "primary"

var validName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$")

type shareRule struct {
	Scheme  string `json:"scheme,omitempty"`
	From    string `json:"from"`
	To      string `json:"to"`
	Service string `json:"service"`
	Target  string `json:"target"`
	Port    int    `json:"port"`
}
type hubConfig struct {
	Peers  map[string]string
	Shares []shareRule
}
type hub struct {
	ctx     context.Context
	path    string
	edit    sync.Mutex
	mu      sync.RWMutex
	cfg     hubConfig
	servers map[string]*link.Server
}

func newHub(ctx context.Context, path string) *hub {
	return &hub{ctx: ctx, path: path, cfg: hubConfig{Peers: map[string]string{}}, servers: map[string]*link.Server{}}
}

func (h *hub) startPeer(name, code string) (*link.Server, error) {
	return link.StartServer(h.ctx, link.ServerConfig{Code: code, ShareDial: func(port uint16) (net.Conn, error) { return h.dialShare(name, port) }})
}

func (h *hub) load(primary *link.Server) error {
	cfg := hubConfig{Peers: map[string]string{}}
	data, err := os.ReadFile(h.path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil {
		if err = json.Unmarshal(data, &cfg); err != nil {
			return err
		}
	}
	initial, err := paircode.Parse(primary.Code())
	if err != nil {
		return err
	}
	used := map[string]bool{initial.Secret: true}
	for name, code := range cfg.Peers {
		key, err := paircode.Parse(code)
		if err != nil || used[key.Secret] || !validName.MatchString(name) || name == primaryPeer || name == "hub" {
			return fmt.Errorf("invalid or duplicate saved identity for peer %q", name)
		}
		used[key.Secret] = true
	}
	h.mu.Lock()
	h.servers[primaryPeer] = primary
	h.cfg = cfg
	h.mu.Unlock()
	h.publish(primaryPeer)
	for name, code := range cfg.Peers {
		go h.restorePeer(name, code)
	}
	return nil
}

// A relay outage for an additional identity must not prevent the primary
// operator socket from becoming available after a hub restart.
func (h *hub) restorePeer(name, code string) {
	for h.ctx.Err() == nil {
		h.edit.Lock()
		h.mu.RLock()
		current := h.cfg.Peers[name] == code
		h.mu.RUnlock()
		if !current {
			h.edit.Unlock()
			return
		}
		s, err := h.startPeer(name, code)
		if err == nil {
			h.mu.Lock()
			h.servers[name] = s
			h.mu.Unlock()
			h.publish(name)
		}
		h.edit.Unlock()
		if err == nil {
			return
		}
		log.Printf("peer %s: retrying transport startup: %v", name, err)
		select {
		case <-h.ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
}

func (h *hub) save(cfg hubConfig) error {
	if err := os.MkdirAll(filepath.Dir(h.path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(h.path), ".peers-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(cfg)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), h.path)
}

func (h *hub) resolve(name string) (string, error) {
	if name == "" && len(h.cfg.Peers) == 0 {
		return primaryPeer, nil
	}
	if name == "" {
		candidate := ""
		for n, s := range h.servers {
			if s.State().Agent.Connected {
				if candidate != "" {
					return "", errors.New("multiple peers connected; specify --peer")
				}
				candidate = n
			}
		}
		if candidate != "" {
			return candidate, nil
		}
	}
	if h.servers[name] != nil || h.cfg.Peers[name] != "" {
		return name, nil
	}
	if name != "" && h.servers[primaryPeer].State().Agent.Name == name {
		return primaryPeer, nil
	}
	return "", fmt.Errorf("select a configured peer (see tailconnect status)")
}

func (h *hub) dialShare(to string, port uint16) (net.Conn, error) {
	h.mu.RLock()
	for _, g := range h.cfg.Shares {
		if g.To == to && g.Port == int(port) {
			src := h.servers[g.From]
			h.mu.RUnlock()
			if g.From == "hub" {
				return net.DialTimeout("tcp", g.Target, localDialTimeout)
			}
			if src == nil {
				return nil, errors.New("source peer unavailable")
			}
			return src.DialPeer(g.Target)
		}
	}
	h.mu.RUnlock()
	return nil, errors.New("service has not been shared with this peer")
}

func (h *hub) publish(name string) {
	h.mu.RLock()
	s := h.servers[name]
	var grants []protocol.PublishedService
	for _, g := range h.cfg.Shares {
		if g.To == name {
			grants = append(grants, protocol.PublishedService{ID: g.Service, Label: g.Service, Port: g.Port, Source: g.From, Target: g.Target, Scheme: g.Scheme})
		}
	}
	h.mu.RUnlock()
	if s != nil {
		s.SetGrants(grants)
	}
}

// assignShare edits a candidate configuration while the registry is locked.
func (h *hub) assignShare(cfg *hubConfig, g shareRule) (int, error) {
	var err error
	if g.From != "hub" {
		g.From, err = h.resolve(g.From)
		if err != nil {
			return 0, err
		}
	}
	g.To, err = h.resolve(g.To)
	if err != nil {
		return 0, err
	}
	ap, err := netip.ParseAddrPort(g.Target)
	if err != nil || !ap.Addr().Is4() || ap.Port() == 0 || g.From == g.To || !validName.MatchString(g.Service) {
		return 0, errors.New("expected distinct peers, a service name and IPv4:port target")
	}
	if g.Port != 0 && (g.Port < 1024 || g.Port > 65535) {
		return 0, errors.New("local port must be between 1024 and 65535")
	}
	if g.Scheme == "" {
		switch ap.Port() {
		case 80, 3000, 8000, 8060, 8080:
			g.Scheme = "http"
		case 443, 8443:
			g.Scheme = "https"
		default:
			g.Scheme = "tcp"
		}
	}
	if g.Scheme != "http" && g.Scheme != "https" && g.Scheme != "tcp" {
		return 0, errors.New("scheme must be http, https or tcp")
	}
	used := map[int]bool{}
	index := -1
	for i, existing := range cfg.Shares {
		if existing.To != g.To {
			continue
		}
		if existing.Service != g.Service {
			used[existing.Port] = true
			continue
		}
		if existing.From != g.From || existing.Target != g.Target {
			return 0, errors.New("share name already assigned to another destination")
		}
		index = i
		if g.Port == 0 {
			g.Port = existing.Port
		}
	}
	if used[g.Port] {
		return 0, errors.New("local port already assigned to another share")
	}
	if len(used) >= 64 {
		return 0, errors.New("recipient share limit reached")
	}
	if g.Port == 0 {
		for g.Port = 24000; used[g.Port]; g.Port++ {
		}
	}
	if index < 0 {
		cfg.Shares = append(cfg.Shares, g)
	} else {
		cfg.Shares[index] = g
	}
	return g.Port, nil
}

func (h *hub) command(q localRequest) (localReply, net.Conn, error) {
	if q.Op == "status" {
		h.mu.RLock()
		defer h.mu.RUnlock()
		r := localReply{Peers: map[string]link.ServerState{}, Shares: h.cfg.Shares}
		for name := range h.cfg.Peers {
			r.Peers[name] = link.ServerState{}
		}
		for name, s := range h.servers {
			state := s.State()
			state.Code = ""
			r.Peers[name] = state
		}
		return r, nil, nil
	}
	if q.Op == "connect" {
		h.mu.RLock()
		name, err := h.resolve(q.Peer)
		s := h.servers[name]
		h.mu.RUnlock()
		if err != nil {
			return localReply{}, nil, err
		}
		if s == nil {
			return localReply{}, nil, errors.New("peer offline")
		}
		conn, err := s.DialPeer(q.Target)
		return localReply{Peer: name}, conn, err
	}
	h.edit.Lock()
	defer h.edit.Unlock()
	h.mu.Lock()
	cfg := hubConfig{Peers: map[string]string{}, Shares: append([]shareRule(nil), h.cfg.Shares...)}
	for k, v := range h.cfg.Peers {
		cfg.Peers[k] = v
	}
	var added, removed *link.Server
	var err error
	var result localReply
	switch q.Op {
	case "add":
		if code := cfg.Peers[q.Peer]; code != "" {
			h.mu.Unlock()
			return localReply{Code: code}, nil, nil
		}
		if !validName.MatchString(q.Peer) || q.Peer == "hub" || h.servers[q.Peer] != nil || h.servers[primaryPeer].State().Agent.Name == q.Peer {
			err = errors.New("invalid or occupied peer name")
			break
		}
		h.mu.Unlock()
		added, err = h.startPeer(q.Peer, "")
		h.mu.Lock()
		if err == nil {
			cfg.Peers[q.Peer] = added.Code()
			result.Code = added.Code()
		}
	case "remove":
		if _, ok := cfg.Peers[q.Peer]; !ok {
			err = errors.New("unknown additional peer")
			break
		}
		delete(cfg.Peers, q.Peer)
		removed = h.servers[q.Peer]
		filtered := cfg.Shares[:0]
		for _, g := range cfg.Shares {
			if g.From != q.Peer && g.To != q.Peer {
				filtered = append(filtered, g)
			}
		}
		cfg.Shares = filtered
	case "share":
		result.Port, err = h.assignShare(&cfg, q.Share)
	default:
		err = errors.New("unknown hub command")
	}
	if err == nil {
		err = h.save(cfg)
	}
	if err != nil {
		h.mu.Unlock()
		if added != nil {
			added.Close()
		}
		return localReply{}, nil, err
	}
	h.cfg = cfg
	if added != nil {
		h.servers[q.Peer] = added
	}
	if removed != nil {
		delete(h.servers, q.Peer)
	}
	names := make([]string, 0, len(h.servers))
	for name := range h.servers {
		names = append(names, name)
	}
	h.mu.Unlock()
	if removed != nil {
		removed.Close()
	}
	sort.Strings(names)
	for _, name := range names {
		h.publish(name)
	}
	return result, nil, nil
}
