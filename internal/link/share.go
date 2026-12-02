package link

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/tailscale/tailcat"
	"github.com/xtaci/smux"
	"golang.org/x/net/proxy"

	"github.com/vynxc/tailconnect/internal/protocol"
)

func (s *Server) serveGrant(stream *smux.Stream, sess *smux.Session) {
	defer stream.Close()
	stream.SetDeadline(time.Now().Add(dialTimeout))
	h, err := protocol.ReadHeader(stream)
	if err != nil || h.Kind != protocol.StreamKindGrant || s.shareDial == nil {
		return
	}
	dst, err := s.shareDial(h.Port)
	if err != nil {
		stream.Write([]byte{1})
		return
	}
	defer dst.Close()
	if _, err = stream.Write([]byte{0}); err != nil {
		return
	}
	stream.SetDeadline(time.Time{})
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-sess.CloseChan():
			dst.Close()
		case <-done:
		}
	}()
	tailcat.ProxyConns(stream, dst)
}

func (c *Client) dialGrant(port uint16) (net.Conn, error) {
	c.mu.Lock()
	sess := c.sess
	c.mu.Unlock()
	if sess == nil {
		return nil, errors.New("hub offline")
	}
	stream, err := sess.OpenStream()
	if err != nil {
		return nil, err
	}
	stream.SetDeadline(time.Now().Add(dialTimeout))
	err = protocol.WriteHeader(stream, protocol.StreamHeader{Version: protocol.Version, Kind: protocol.StreamKindGrant, Port: port})
	var reply [1]byte
	if err == nil {
		_, err = io.ReadFull(stream, reply[:])
	}
	if err == nil && reply[0] != 0 {
		err = errors.New("shared endpoint denied or offline")
	}
	if err != nil {
		stream.Close()
		return nil, err
	}
	stream.SetDeadline(time.Time{})
	return stream, nil
}

func (s *Server) SetGrants(grants []protocol.PublishedService) {
	s.mu.Lock()
	if slices.Equal(s.grants, grants) {
		s.mu.Unlock()
		return
	}
	s.grants = grants
	s.mu.Unlock()
	s.sendContext()
}

type streamDialer struct{ net.Conn }

func (d streamDialer) Dial(network, address string) (net.Conn, error) { return d.Conn, nil }

// DialPeer opens the authenticated peer's published service directly. The SOCKS
// negotiation stays on that same stream even if the peer reconnects mid-dial.
func (s *Server) DialPeer(target string) (net.Conn, error) {
	ap, err := netip.ParseAddrPort(target)
	id := target
	if err == nil {
		id = gatewayService
	}
	s.mu.Lock()
	rs := s.reverse
	if rs == nil {
		s.mu.Unlock()
		return nil, errors.New("peer offline")
	}
	_, ok := rs.byID[id]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("peer does not publish %q", id)
	}
	st, err := rs.sess.OpenStream()
	if err != nil {
		return nil, err
	}
	st.SetDeadline(time.Now().Add(dialTimeout))
	if err = protocol.WriteHeader(st, protocol.StreamHeader{Version: protocol.Version, Service: id}); err == nil && ap.IsValid() {
		d, _ := proxy.SOCKS5("tcp", "peer", nil, streamDialer{st})
		_, err = d.Dial("tcp", ap.String())
	}
	if err != nil {
		st.Close()
		return nil, err
	}
	st.SetDeadline(time.Time{})
	return st, nil
}

func (c *Client) syncGrants(grants []protocol.PublishedService) []protocol.PublishedService {
	c.grantMu.Lock()
	defer c.grantMu.Unlock()
	if c.grantListeners == nil {
		c.grantListeners = make(map[uint16]net.Listener)
	}
	active := map[uint16]bool{}
	var ready []protocol.PublishedService
	for i, g := range grants {
		if i >= 64 || c.ctx.Err() != nil {
			break
		}
		if g.Port < 1024 || g.Port > 65535 || len(g.ID) == 0 || len(g.ID) > 64 || !safeID(g.ID) {
			continue
		}
		port := uint16(g.Port)
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		if c.grantListeners[port] == nil {
			ln, err := net.Listen("tcp4", addr)
			if err != nil {
				c.logf("share %s: %v", g.ID, err)
				g.URL = ""
				g.Label = g.ID + " (local port unavailable)"
				ready = append(ready, g)
				continue
			}
			c.grantListeners[port] = ln
			fw := tcpForward{ln: ln, grantPort: port, client: c}
			go fw.accept()
		}
		active[port] = true
		scheme := g.Scheme
		if scheme != "http" && scheme != "https" {
			scheme = "tcp"
		}
		g.URL = scheme + "://" + addr
		ready = append(ready, g)
	}
	for port, ln := range c.grantListeners {
		if !active[port] {
			ln.Close()
			delete(c.grantListeners, port)
		}
	}
	return ready
}

func (c *Client) DialHub(peer, target string) (net.Conn, error) {
	ap, err := netip.ParseAddrPort(target)
	st := c.State()
	if !st.Connected {
		return nil, errors.New("hub offline")
	}
	if st.Context != nil {
		for _, g := range st.Context.Grants {
			if peer != "" && peer != g.Source {
				continue
			}
			if g.ID == target || (peer != "" && g.Target == target) {
				return c.dialGrant(uint16(g.Port))
			}
		}
	}
	if err != nil || (peer != "" && peer != "hub") {
		return nil, errors.New("endpoint is not shared with this peer")
	}
	ctx, cancel := context.WithTimeout(c.ctx, dialTimeout)
	defer cancel()
	return c.dialTCP(ctx, ap)
}
