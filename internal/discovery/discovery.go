// Package discovery collects IPv4 service advertisements on one selected LAN.
package discovery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/textproto"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
)

type Record struct {
	Protocol string `json:"protocol"`
	Source   string `json:"source"`
	Service  string `json:"service"`
	Name     string `json:"name,omitempty"`
	Target   string `json:"target,omitempty"`
	Port     uint16 `json:"port,omitempty"`
	Location string `json:"location,omitempty"`
}

type collection struct {
	sync.Mutex
	records map[Record]time.Time
}

func (c *collection) update(r Record, seconds uint32) {
	c.Lock()
	defer c.Unlock()
	if r.Protocol == "ssdp" {
		for k := range c.records {
			if k.Protocol == r.Protocol && k.Source == r.Source && k.Service == r.Service && k.Name == r.Name && (k.Location != r.Location || seconds == 0) {
				delete(c.records, k)
			}
		}
	}
	if seconds == 0 {
		delete(c.records, r)
		return
	}
	now := time.Now()
	if _, found := c.records[r]; !found && len(c.records) >= 2048 {
		for k, until := range c.records {
			if !until.After(now) {
				delete(c.records, k)
			}
		}
		if len(c.records) >= 2048 {
			return
		}
	}
	c.records[r] = now.Add(time.Duration(min(seconds, 86400)) * time.Second)
}

func (c *collection) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" || r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	rows := []Record{}
	c.Lock()
	for k, until := range c.records {
		if time.Now().Before(until) {
			rows = append(rows, k)
		} else {
			delete(c.records, k)
		}
	}
	c.Unlock()
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Service != b.Service {
			return a.Service < b.Service
		}
		return a.Name < b.Name
	})
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(rows)
}

func ssdp(data []byte, src string, add func(Record, uint32)) {
	r := textproto.NewReader(bufio.NewReader(bytes.NewReader(data)))
	line, err := r.ReadLine()
	if err != nil || (line != "NOTIFY * HTTP/1.1" && !strings.HasPrefix(line, "HTTP/1.1 200 ")) {
		return
	}
	h, err := r.ReadMIMEHeader()
	if err != nil {
		return
	}
	service := h.Get("NT")
	if service == "" {
		service = h.Get("ST")
	}
	if service == "" {
		return
	}
	row := Record{Protocol: "ssdp", Source: src, Service: service, Name: h.Get("USN"), Location: h.Get("Location")}
	ttl := uint32(1800)
	for _, p := range strings.Split(h.Get("Cache-Control"), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && strings.EqualFold(k, "max-age") {
			if n, e := strconv.ParseUint(strings.TrimSpace(v), 10, 32); e == nil {
				ttl = uint32(n)
			}
		}
	}
	if strings.EqualFold(h.Get("NTS"), "ssdp:byebye") {
		ttl = 0
	}
	add(row, ttl)
}

func mdns(data []byte, src string, add func(Record, uint32)) {
	var m dnsmessage.Message
	if m.Unpack(data) != nil || !m.Response {
		return
	}
	for _, r := range append(m.Answers, m.Additionals...) {
		row := Record{Protocol: "mdns", Source: src, Service: r.Header.Name.String()}
		switch body := r.Body.(type) {
		case *dnsmessage.PTRResource:
			row.Name = body.PTR.String()
		case *dnsmessage.SRVResource:
			row.Target = body.Target.String()
			row.Port = body.Port
		case *dnsmessage.AResource:
			row.Target = netip.AddrFrom4(body.A).String()
		default:
			continue
		}
		add(row, r.Header.TTL)
	}
}

func queries() []byte {
	m := dnsmessage.Message{}
	for _, service := range []string{"_services._dns-sd._udp.local.", "_viziocast._tcp.local.", "_googlecast._tcp.local.", "_airplay._tcp.local."} {
		m.Questions = append(m.Questions, dnsmessage.Question{Name: dnsmessage.MustNewName(service), Type: dnsmessage.TypePTR, Class: dnsmessage.ClassINET})
	}
	b, _ := m.Pack()
	return b
}

// Start publishes a loopback HTTP snapshot and closes every socket with ctx.
func Start(ctx context.Context, ifaceName string) (string, error) {
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return "", err
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return "", err
	}
	var local net.IP
	for _, addr := range addrs {
		ip, _, e := net.ParseCIDR(addr.String())
		if e == nil && ip.To4() != nil {
			local = ip.To4()
			break
		}
	}
	if local == nil {
		return "", fmt.Errorf("interface %s has no IPv4 address", ifaceName)
	}
	return StartOnInterface(ctx, iface, local)
}

// StartOnInterface uses the interface identity supplied by Android's network
// APIs. Android restricts netlink interface enumeration in child processes.
func StartOnInterface(ctx context.Context, iface *net.Interface, local net.IP) (string, error) {
	if iface.Index <= 0 || local.To4() == nil {
		return "", fmt.Errorf("invalid IPv4 discovery interface")
	}
	ctx, cancel := context.WithCancel(ctx)
	success := false
	defer func() {
		if !success {
			cancel()
		}
	}()
	c := &collection{records: make(map[Record]time.Time)}
	mgroup := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	sgroup := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	listen := func(conn *net.UDPConn, parse func([]byte, string, func(Record, uint32))) error {
		context.AfterFunc(ctx, func() { conn.Close() })
		pc := ipv4.NewPacketConn(conn)
		if err := pc.SetControlMessage(ipv4.FlagInterface, true); err != nil {
			return err
		}
		go func() {
			buf := make([]byte, 16384)
			for {
				n, info, peer, e := pc.ReadFrom(buf)
				if e != nil {
					return
				}
				if info != nil && info.IfIndex == iface.Index && n < len(buf) {
					parse(buf[:n], peer.(*net.UDPAddr).IP.String(), c.update)
				}
			}
		}()
		return nil
	}
	m, err := net.ListenMulticastUDP("udp4", iface, mgroup)
	if err != nil {
		return "", err
	}
	if err := listen(m, mdns); err != nil {
		return "", err
	}
	s, err := net.ListenMulticastUDP("udp4", iface, sgroup)
	if err != nil {
		return "", err
	}
	if err := listen(s, ssdp); err != nil {
		return "", err
	}
	q, err := net.ListenUDP("udp4", &net.UDPAddr{IP: local})
	if err != nil {
		return "", err
	}
	if err := listen(q, ssdp); err != nil {
		return "", err
	}
	for _, sock := range []*net.UDPConn{m, q} {
		if err := ipv4.NewPacketConn(sock).SetMulticastInterface(iface); err != nil {
			return "", err
		}
	}
	if err := ipv4.NewPacketConn(m).SetMulticastTTL(255); err != nil {
		return "", err
	}
	probe := func() error {
		if _, err := m.WriteToUDP(queries(), mgroup); err != nil {
			return err
		}
		_, err := q.WriteToUDP([]byte("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: ssdp:all\r\n\r\n"), sgroup)
		return err
	}
	if err := probe(); err != nil {
		return "", err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	server := &http.Server{Handler: c, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 15 * time.Second, WriteTimeout: 10 * time.Second}
	context.AfterFunc(ctx, func() { server.Close(); ln.Close() })
	go server.Serve(ln)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				probe()
			}
		}
	}()
	success = true
	return ln.Addr().String(), nil
}
