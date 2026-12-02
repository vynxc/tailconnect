package main

import (
	"context"
	"net"
	"path/filepath"
	"testing"
)

func TestGrantBoundToRecipient(t *testing.T) {
	h := newHub(context.Background(), filepath.Join(t.TempDir(), "hub.json"))
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	h.cfg.Shares = []shareRule{{From: "hub", To: "phone", Service: "web", Target: ln.Addr().String(), Port: 24000}}
	for _, q := range []struct {
		peer string
		port uint16
	}{{"other", 24000}, {"phone", 24001}} {
		if conn, err := h.dialShare(q.peer, q.port); err == nil {
			conn.Close()
			t.Fatal("unassigned grant accepted", q)
		}
	}
	c, err := h.dialShare("phone", 24000)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestStableGrantAssignment(t *testing.T) {
	h := newHub(context.Background(), "")
	h.cfg.Peers["phone"] = "fixture"
	cfg := hubConfig{}
	r := shareRule{From: "hub", To: "phone", Service: "tv", Target: "192.168.1.20:8060"}
	p, err := h.assignShare(&cfg, r)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := h.assignShare(&cfg, r); again != p || err != nil {
		t.Fatal("assignment changed", again, err)
	}
	r.Port = p + 1
	if next, err := h.assignShare(&cfg, r); next != p+1 || err != nil || len(cfg.Shares) != 1 {
		t.Fatal("reassigning port failed", cfg.Shares, err)
	}
	r.Service = "other"
	if _, err := h.assignShare(&cfg, r); err == nil {
		t.Fatal("accepted duplicate port")
	}
}
