package link

import (
	"context"
	"net"
	"testing"

	"github.com/vynxc/tailconnect/internal/protocol"
)

func TestGrantPortConflictAndReuse(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	g := protocol.PublishedService{ID: "web", Scheme: "https", Port: occupied.Addr().(*net.TCPAddr).Port}
	c := Client{ctx: context.Background(), logf: t.Logf}
	defer c.syncGrants(nil)
	r := c.syncGrants([]protocol.PublishedService{g})
	if len(r) != 1 || r[0].URL != "" || len(c.grantListeners) != 0 {
		t.Fatal("occupied port advertised as usable", r)
	}
	occupied.Close()
	r = c.syncGrants([]protocol.PublishedService{g})
	if r[0].URL != "https://"+occupied.Addr().String() {
		t.Fatalf("unexpected endpoint %v", r)
	}
	port := uint16(g.Port)
	first := c.grantListeners[port]
	c.syncGrants([]protocol.PublishedService{g})
	if c.grantListeners[port] != first {
		t.Fatal("unchanged grant replaced its listener")
	}
	c.syncGrants(nil)
	if len(c.grantListeners) != 0 {
		t.Fatal("listener survived grant removal")
	}
}
