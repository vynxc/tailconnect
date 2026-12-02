package discovery

import (
	"golang.org/x/net/dns/dnsmessage"
	"testing"
	"time"
)

func TestSSDPAnnouncementAndDeparture(t *testing.T) {
	c := collection{records: map[Record]time.Time{}}
	base := "NOTIFY * HTTP/1.1\r\nNT: urn:dial\r\nUSN: uuid:vizio\r\n"
	ssdp([]byte(base+"NTS: ssdp:alive\r\nLocation: http://example.local/description.xml\r\n\r\n"), "192.168.1.4", c.update)
	if len(c.records) != 1 {
		t.Fatal(c.records)
	}
	ssdp([]byte(base+"NTS: ssdp:byebye\r\n\r\n"), "192.168.1.4", c.update)
	if len(c.records) != 0 {
		t.Fatal(c.records)
	}
}

func TestVizioMDNS(t *testing.T) {
	name := dnsmessage.MustNewName("LivingRoom._viziocast._tcp.local.")
	target := dnsmessage.MustNewName("tv.local.")
	m := dnsmessage.Message{Header: dnsmessage.Header{Response: true}, Additionals: []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: name, Class: dnsmessage.ClassINET, TTL: 120}, Body: &dnsmessage.SRVResource{Port: 7345, Target: target}}}}
	data, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	c := collection{records: map[Record]time.Time{}}
	mdns(data, "192.168.1.4", c.update)
	want := Record{Protocol: "mdns", Service: name.String(), Target: target.String(), Port: 7345, Source: "192.168.1.4"}
	if _, ok := c.records[want]; !ok {
		t.Fatal(c.records)
	}
}
