package link

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

const gatewayService = "agent-lan"

type GatewayRule struct {
	prefix     netip.Prefix
	port       uint16
	allPrivate bool
}

func ParseGatewayRule(raw string) (GatewayRule, error) {
	if raw == "private" {
		return GatewayRule{allPrivate: true}, nil
	}
	host, port, ok := strings.Cut(raw, ":")
	p, err := parsePrefix(host)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if !ok || err != nil || (port != "*" && (portErr != nil || n == 0)) || !p.Addr().IsPrivate() {
		return GatewayRule{}, fmt.Errorf("--gateway-allow wants private or a private IPv4 address/CIDR with a TCP port or *, got %q", raw)
	}
	// A masked prefix beginning at a private address can still span public addresses.
	for _, block := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		lan := netip.MustParsePrefix(block)
		if lan.Contains(p.Addr()) && p.Bits() >= lan.Bits() {
			return GatewayRule{prefix: p, port: uint16(n)}, nil
		}
	}
	return GatewayRule{}, fmt.Errorf("--gateway-allow prefix %s extends outside private space", p)
}

func (rule GatewayRule) allows(target netip.AddrPort) bool {
	if target.Port() == 0 {
		return false
	}
	if rule.allPrivate {
		return target.Addr().Is4() && target.Addr().IsPrivate()
	}
	return rule.prefix.Contains(target.Addr()) && (rule.port == 0 || rule.port == target.Port())
}

func (c *Client) dialGateway(ctx context.Context, target netip.AddrPort) (net.Conn, error) {
	for _, rule := range c.cfg.GatewayRules {
		if rule.allows(target) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", target.String())
		}
	}
	return nil, errors.New("destination outside gateway allowlist")
}
