package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tailscale/tailcat"

	"github.com/vynxc/tailconnect/internal/discovery"
	"github.com/vynxc/tailconnect/internal/link"
)

const localDialTimeout = 10 * time.Second

type localRequest struct {
	Op, Peer, Target string
	Share            shareRule
}
type localReply struct {
	Peer   string                      `json:"peer,omitempty"`
	Error  string                      `json:"error,omitempty"`
	Code   string                      `json:"code,omitempty"`
	Port   int                         `json:"port,omitempty"`
	Peers  map[string]link.ServerState `json:"peers,omitempty"`
	Agent  *link.ClientState           `json:"agent,omitempty"`
	Shares []shareRule                 `json:"shares,omitempty"`
}
type localHandler func(localRequest) (localReply, net.Conn, error)

// Read exactly one frame so the next byte remains part of the TCP payload.
func readFrame(c net.Conn, v any) error {
	var header [4]byte
	if _, err := io.ReadFull(c, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > 1<<20 {
		return errors.New("invalid local control frame size")
	}
	buf := make([]byte, size)
	if _, err := io.ReadFull(c, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, v)

}

func writeFrame(c net.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = c.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(data))), data...))
	return err
}

func serveLocal(ctx context.Context, path string, handler localHandler) error {
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return err
	}
	if dir.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("control socket requires a private directory (0700)")
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err = os.Chmod(path, 0600); err != nil {
		ln.Close()
		return err
	}
	context.AfterFunc(ctx, func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(localDialTimeout))
				var q localRequest
				if readFrame(c, &q) != nil {
					return
				}
				r, remote, err := handler(q)
				if err == nil && remote != nil {
					defer remote.Close()
				}
				if err != nil {
					r.Error = err.Error()
				}
				c.SetDeadline(time.Now().Add(localDialTimeout))
				if writeFrame(c, r) != nil {
					return
				}
				if err == nil && remote != nil {
					c.SetDeadline(time.Time{})
					tailcat.ProxyConns(c, remote)
				}
			}()
		}
	}()
	return nil
}

func localCall(path string, q localRequest) (net.Conn, localReply, error) {
	var r localReply
	c, err := net.DialTimeout("unix", path, localDialTimeout)
	if err != nil {
		return nil, r, err
	}
	c.SetDeadline(time.Now().Add(90 * time.Second))
	err = writeFrame(c, q)
	if err == nil {
		err = readFrame(c, &r)
	}
	if err == nil && r.Error != "" {
		err = errors.New(r.Error)
	}
	if err != nil {
		c.Close()
		return nil, r, err
	}
	c.SetDeadline(time.Time{})
	return c, r, nil
}

func operator(op string, args []string) error {
	fs := flag.NewFlagSet(op, flag.ContinueOnError)
	path := fs.String("socket", os.Getenv("TAILCONNECT_SOCKET"), "local daemon socket")
	role := fs.String("role", "", "server or agent")
	peer := fs.String("peer", "", "peer name")
	jsonOut := fs.Bool("json", false, "machine-readable status")
	listen := fs.String("listen", "127.0.0.1:0", "local forward endpoint")
	var share shareRule
	fs.IntVar(&share.Port, "local-port", 0, "stable recipient loopback port for a share")
	fs.StringVar(&share.Scheme, "scheme", "", "share link scheme: tcp, http or https")
	fs.StringVar(&share.From, "from", "", "source peer or hub")
	fs.StringVar(&share.To, "to", "", "recipient peer")
	fs.StringVar(&share.Service, "service", "", "service name")
	fs.StringVar(&share.Target, "target", "", "IPv4:port")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *role != "" && *role != "server" && *role != "agent" {
		return errors.New("invalid daemon role")
	}
	if *path == "" {
		if *role == "" {
			*role = "server"
			_, hubErr := os.Stat("/run/tailconnect-server/control.sock")
			_, agentErr := os.Stat("/run/tailconnect-agent/control.sock")
			if os.IsNotExist(hubErr) && agentErr == nil {
				*role = "agent"
			} else if hubErr == nil && agentErr == nil {
				return errors.New("both daemon roles are running; specify --role server or --role agent")
			}
		}
		*path = "/run/tailconnect-" + *role + "/control.sock"
	}
	q := localRequest{Op: op, Peer: *peer, Share: share}
	switch op {
	case "peer":
		if fs.NArg() != 2 || (fs.Arg(0) != "add" && fs.Arg(0) != "remove") {
			return errors.New("usage: peer add|remove NAME")
		}
		q.Op, q.Peer = fs.Arg(0), fs.Arg(1)
	case "discover":
		q.Op = "connect"
		q.Target = "lan-discovery"
	case "connect", "forward":
		if fs.NArg() == 2 {
			ap, err := netip.ParseAddrPort(net.JoinHostPort(fs.Arg(0), fs.Arg(1)))
			if err != nil || !ap.Addr().Is4() || ap.Port() == 0 {
				return errors.New("expected IPv4 address and TCP port")
			}
			q.Target = ap.String()
		} else if fs.NArg() == 1 && validName.MatchString(fs.Arg(0)) {
			q.Target = fs.Arg(0)
		} else {
			return errors.New("expected HOST PORT or SERVICE")
		}
		q.Op = "connect"
	case "share":
		if share.From == "" || share.To == "" {
			return errors.New("--from and --to are required")
		}
	}
	if op == "forward" {
		a, err := netip.ParseAddrPort(*listen)
		if err != nil || !a.Addr().IsLoopback() {
			return errors.New("--listen must be a loopback IP:port")
		}
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			return err
		}
		defer ln.Close()
		fmt.Println(ln.Addr())
		for {
			c, err := ln.Accept()
			if err != nil {
				return err
			}
			go func() {
				remote, _, err := localCall(*path, q)
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					c.Close()
					return
				}
				tailcat.ProxyConns(c, remote)
			}()
		}
	}
	c, r, err := localCall(*path, q)
	if err != nil {
		return err
	}
	defer c.Close()
	switch {
	case op == "discover":
		c.SetDeadline(time.Now().Add(localDialTimeout))
		if _, err := fmt.Fprint(c, "GET / HTTP/1.0\r\nHost: localhost\r\n\r\n"); err != nil {
			return err
		}
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("discovery: %s", resp.Status)
		}
		var records []discovery.Record
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&records); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"peer": r.Peer, "records": records})
	case op == "connect":
		sent := make(chan error, 1)
		go func() { _, e := io.Copy(c, os.Stdin); c.(*net.UnixConn).CloseWrite(); sent <- e }()
		_, err = io.Copy(os.Stdout, c)
		os.Stdout.Close() // Let the calling application observe the remote FIN immediately.
		if err != nil {
			return err
		}
		return <-sent
	case r.Code != "":
		fmt.Println(r.Code)
	case r.Port != 0:
		fmt.Println("Recipient loopback port", strconv.Itoa(r.Port))
	case op == "status":
		if *jsonOut {
			return json.NewEncoder(os.Stdout).Encode(r)
		}
		b, _ := json.MarshalIndent(r, "", "  ")
		fmt.Println(string(b))
	}
	return nil
}
