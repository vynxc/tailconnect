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
	prefix netip.Prefix
	port   uint16
}

func ParseGatewayRule(raw string) (GatewayRule, error) {
	host, port, ok := strings.Cut(raw, ":")
	p, err := parsePrefix(host)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if !ok || err != nil || portErr != nil || n == 0 || !p.Addr().IsPrivate() {
		return GatewayRule{}, fmt.Errorf("--gateway-allow wants a private IPv4 address or CIDR and TCP port, got %q", raw)
	}
	// A masked prefix beginning at a private address can still span public addresses.
	for _, block := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"} {
		lan := netip.MustParsePrefix(block)
		if lan.Contains(p.Addr()) && p.Bits() >= lan.Bits() {
			return GatewayRule{p, uint16(n)}, nil
		}
	}
	return GatewayRule{}, fmt.Errorf("--gateway-allow prefix %s extends outside private space", p)
}

func (c *Client) dialGateway(ctx context.Context, target netip.AddrPort) (net.Conn, error) {
	for _, rule := range c.cfg.GatewayRules {
		if rule.port == target.Port() && rule.prefix.Contains(target.Addr()) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", target.String())
		}
	}
	return nil, errors.New("destination outside gateway allowlist")
}
