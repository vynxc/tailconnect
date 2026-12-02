package link

import (
	"context"
	"encoding/binary"
	"github.com/vynxc/tailconnect/internal/protocol"
	"github.com/xtaci/smux"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestGatewayRules(t *testing.T) {
	for _, raw := range []string{"192.168.88.12:8060", "192.168.88.0/24:8060"} {
		r, err := ParseGatewayRule(raw)
		if err != nil || !r.prefix.Contains(netip.MustParseAddr("192.168.88.12")) || r.port != 8060 {
			t.Fatalf("%s: %v %v", raw, r, err)
		}
		c := Client{cfg: ClientConfig{GatewayRules: []GatewayRule{r}}}
		for _, target := range []string{"192.168.88.12:80", "192.168.89.12:8060"} {
			if _, err := c.dialGateway(context.Background(), netip.MustParseAddrPort(target)); err == nil || err.Error() != "destination outside gateway allowlist" {
				t.Fatalf("%s: %v", target, err)
			}
		}
	}
	for _, raw := range []string{"10.0.0.0/7:80", "localhost:80", "127.0.0.1:80", "192.168.1.1:0", "192.168.1.1:65536", "192.168.1.0/24", "8.8.8.8:53"} {
		if _, err := ParseGatewayRule(raw); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestNetworkWideGateway(t *testing.T) {
	for _, raw := range []string{"private", "192.168.88.0/24:*"} {
		r, err := ParseGatewayRule(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, addr := range []string{"192.168.88.12:8060", "192.168.88.250:65535", "192.168.88.14:1"} {
			if !r.allows(netip.MustParseAddrPort(addr)) {
				t.Errorf("%s rejected %s", raw, addr)
			}
		}
		for _, addr := range []string{"127.0.0.1:22", "8.8.8.8:53", "192.168.88.12:0", "169.254.169.254:80", "[fd00::1]:80"} {
			if r.allows(netip.MustParseAddrPort(addr)) {
				t.Errorf("%s accepted %s", raw, addr)
			}
		}
		for _, addr := range []string{"10.2.3.4:443", "172.31.10.2:8080"} {
			if r.allows(netip.MustParseAddrPort(addr)) != (raw == "private") {
				t.Errorf("%s unexpected match for %s", raw, addr)
			}
		}
	}
}

func TestGatewayStream(t *testing.T) {
	backend, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	go func() {
		conn, err := backend.Accept()
		if err == nil {
			defer conn.Close()
			conn.Write([]byte("ok"))
		}
	}()
	port := uint16(backend.Addr().(*net.TCPAddr).Port)
	// Inject a loopback rule only in this test so it never depends on a LAN interface.
	client := Client{cfg: ClientConfig{GatewayRules: []GatewayRule{{prefix: netip.MustParsePrefix("127.0.0.1/32"), port: port}}}}
	a, b := net.Pipe()
	server, err := smux.Server(a, muxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	agent, err := smux.Client(b, muxConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	go client.acceptAgentStreams(agent)
	stream, err := server.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	stream.SetDeadline(time.Now().Add(3 * time.Second))
	if err := protocol.WriteHeader(stream, protocol.StreamHeader{Version: protocol.Version, Service: gatewayService}); err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	var hello [2]byte
	if _, err := io.ReadFull(stream, hello[:]); err != nil || hello != [2]byte{5, 0} {
		t.Fatalf("handshake: %v %v", hello, err)
	}
	req := binary.BigEndian.AppendUint16([]byte{5, 1, 0, 1, 127, 0, 0, 1}, port)
	if _, err := stream.Write(req); err != nil {
		t.Fatal(err)
	}
	var reply [12]byte
	if _, err := io.ReadFull(stream, reply[:]); err != nil || reply[1] != 0 || string(reply[10:]) != "ok" {
		t.Fatalf("forward: %v %v", reply, err)
	}
}
