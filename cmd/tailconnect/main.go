// Command tailconnect pairs an Android phone and an agent over a serverless
// Tailcat tunnel. The phone exposes selected LAN destinations; the agent can
// also publish local services back to the phone.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vynxc/tailconnect/internal/discovery"
	"github.com/vynxc/tailconnect/internal/link"
	"github.com/vynxc/tailconnect/internal/paircode"
	"github.com/vynxc/tailconnect/internal/protocol"
)

const version = "0.3.0"

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "status", "peer", "connect", "forward", "share", "discover":
		if err := operator(os.Args[1], os.Args[2:]); err != nil {
			fatal(err)
		}
	case "server", "serve":
		serve(os.Args[2:])
	case "agent":
		agent(os.Args[2:])
	case "parse":
		parse(os.Args[2:])
	case "save":
		save(os.Args[2:])
	case "forget":
		forget(os.Args[2:])
	case "version", "--version", "-version":
		fmt.Printf("tailconnect %s %s/%s\n", version, runtime.GOOS, runtime.GOARCH)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `tailconnect %s

  tailconnect status [--json] [--role server|agent]
  tailconnect discover --peer NAME
  tailconnect peer add|remove NAME
  tailconnect connect|forward [--peer NAME] HOST PORT
  tailconnect share --from PEER --to PEER --service NAME --target IP:PORT

  tailconnect serve [flags]
      Run the gateway on this host. "server" is an alias for "serve".
      --code reuses a persistent code; --secret only sets its secret.
      The Android app runs the same server; this command is for testing and
      for using a Linux/Android device as the network gateway.

  tailconnect agent --code CODE [flags]
      Connect to the phone, expose local services to it, and optionally
      provide a local SOCKS5 proxy and port forwards into the phone's LAN.

  tailconnect parse CODE
      Normalize a code and print its link and DERP residue.

  tailconnect save CODE
      Save a code so tailconnect agent can reconnect without --code.

  tailconnect forget
      Remove the saved code.

Examples:
  tailconnect serve --allow 192.168.1.0/24
  tailconnect serve --allow 192.168.1.0/24 --allow-loopback
  tailconnect agent --code ABCD-EFGH-JKMNP --socks 127.0.0.1:1080
  tailconnect agent --code ABCD-EFGH-JKMNP \
      --forward 5555=192.168.1.50:5555 \
      --expose web=127.0.0.1:3000

`, version)
}

func serve(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	codeFile := fs.String("code-file", "", "read a persistent pairing code from a file and omit it from startup output")
	socket := fs.String("operator-socket", "", "enable the local hub API on this private Unix socket")
	stateFile := fs.String("peer-state", "", "private persistent hub configuration")
	secret := fs.String("secret", "", "12-character secret; empty generates one")
	code := fs.String("code", "", "persistent pairing code to reuse across server restarts")
	allow := &stringList{}
	fs.Var(allow, "allow", "private IPv4 LAN prefix or address to share (repeatable, comma-separated)")
	allowLoopback := fs.Bool("allow-loopback", false, "also allow the phone-side localhost (dangerous)")
	controlPort := fs.Uint("control-port", uint(protocolControlPort()), "tailcat control port")
	parentPID := fs.Int("parent-pid", 0, "exit if this parent PID goes away (Android service)")
	phoneName := fs.String("phone-name", "", "phone name shown to the agent")
	appVersion := fs.String("app-version", version, "phone app version shown to the agent")
	networkType := fs.String("network-type", "unknown", "wifi, ethernet, cellular, or unknown")
	lanAddress := fs.String("lan-address", "", "phone's own LAN IPv4 address")
	lanPrefix := fs.String("lan-prefix", "", "phone's LAN IPv4 prefix")
	gateway := fs.String("gateway", "", "phone's default gateway")
	dns := &stringList{}
	fs.Var(dns, "dns", "phone DNS server (repeatable)")
	jsonState := fs.Bool("json", false, "print machine-readable JSON lines")
	verbose := fs.Bool("verbose", false, "enable Tailcat networking logs")
	_ = fs.Parse(args)
	*code = resolveCode(*code, *codeFile)

	policy, err := link.ParsePolicy(allow.values, *allowLoopback)
	if err != nil {
		fatal(err)
	}
	if *phoneName == "" {
		*phoneName, _ = os.Hostname()
	}
	if *lanPrefix == "" && len(policy.Prefixes) > 0 {
		*lanPrefix = policy.Prefixes[0].String()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	watchParent(ctx, *parentPID, stop)

	var jsonMu sync.Mutex
	var manager *hub
	var dialShare func(uint16) (net.Conn, error)
	if *socket != "" {
		if *stateFile == "" {
			fatal(fmt.Errorf("--peer-state required with --operator-socket"))
		}
		manager = newHub(ctx, *stateFile)
		dialShare = func(p uint16) (net.Conn, error) { return manager.dialShare(primaryPeer, p) }
	}
	srv, err := link.StartServer(ctx, link.ServerConfig{
		Secret:      *secret,
		ShareDial:   dialShare,
		Code:        *code,
		Policy:      policy,
		ControlPort: uint16(*controlPort),
		Verbose:     *verbose,
		PhoneName:   *phoneName,
		AppVersion:  *appVersion,
		NetworkType: *networkType,
		LANAddress:  *lanAddress,
		LANPrefix:   *lanPrefix,
		Gateway:     *gateway,
		DNSServers:  dns.values,
		OnState: func(state link.ServerState) {
			if *codeFile != "" {
				state.Code = ""
			}
			if *jsonState {
				jsonMu.Lock()
				defer jsonMu.Unlock()
				enc := json.NewEncoder(os.Stdout)
				_ = enc.Encode(map[string]any{"type": "state", "state": state})
				return
			}
			fmt.Printf("\nagent: %s\n", agentLine(state.Agent))
			for _, svc := range state.Services {
				fmt.Printf("  service %-12s %-24s %s\n", svc.ID, svc.Label, svc.URL)
			}
		},
	})
	if err != nil {
		fatal(err)
	}
	defer srv.Close()
	if manager != nil {
		if err := manager.load(srv); err != nil {
			fatal(err)
		}
		if err := serveLocal(ctx, *socket, manager.command); err != nil {
			fatal(err)
		}
	}
	go func() { _ = srv.ReadContextInput(os.Stdin) }()

	started := map[string]any{
		"type":        "started",
		"code":        srv.Code(),
		"link":        paircode.Link(srv.Code()),
		"policy":      srv.Policy().String(),
		"controlPort": srv.ControlPort(),
		"region":      srv.RegionID(),
	}
	if *codeFile != "" {
		delete(started, "code")
		delete(started, "link")
	}
	if *jsonState {
		jsonMu.Lock()
		_ = json.NewEncoder(os.Stdout).Encode(started)
		jsonMu.Unlock()
	} else {
		fmt.Printf("tailconnect %s\n", version)
		if *codeFile == "" {
			fmt.Printf("code:    %s\n", srv.Code())
			fmt.Printf("link:    %s\n", paircode.Link(srv.Code()))
		}
		fmt.Printf("policy:  %s\n", srv.Policy())
		fmt.Printf("control: %d\n", srv.ControlPort())
		fmt.Printf("region:  %d\n", srv.RegionID())
		fmt.Printf("\nWaiting for the agent. Ctrl-C stops the server.\n")
	}
	<-ctx.Done()
}

func watchParent(ctx context.Context, parentPID int, stop func()) {
	if parentPID > 0 {
		go func() {
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					if os.Getppid() != parentPID {
						stop()
						return
					}
				}
			}
		}()
	}
}

func resolveCode(code, path string) string {
	if path == "" {
		return code
	}
	if code != "" {
		fatal(fmt.Errorf("--code and --code-file cannot be combined"))
	}
	stored, err := readCodeFile(path)
	if err != nil {
		fatal(err)
	}
	return stored
}

func readCodeFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	parsed, err := paircode.ParseLink(strings.TrimSpace(string(data)))
	if err != nil {
		return "", fmt.Errorf("invalid pairing code in %s", path)
	}
	return parsed.Code, nil
}

func agent(args []string) {
	fs := flag.NewFlagSet("agent", flag.ExitOnError)
	parentPID := fs.Int("parent-pid", 0, "stop when Android owner exits")
	codeFile := fs.String("code-file", "", "read a persistent pairing code from a file and omit it from startup output")
	code := fs.String("code", "", "pairing code or tailconnect://pair/ link")
	name := fs.String("name", "", "agent name shown on the phone")
	socks := fs.String("socks", "", "local SOCKS5 listen address, e.g. 127.0.0.1:1080")
	noAutoADB := fs.Bool("no-auto-adb", false, "do not create local forwards for discovered wireless-debugging endpoints")
	saveCode := fs.Bool("save", false, "save the code for future reconnects")
	socket := fs.String("operator-socket", "", "enable local agent status and connect on a private Unix socket")
	discover := fs.String("discover-interface", "", "discover SSDP and mDNS services on this IPv4 LAN interface")
	gatewayAllow := &stringList{}
	fs.Var(gatewayAllow, "gateway-allow", "agent LAN TCP access: private for all reachable private IPv4 networks, or IP/CIDR:port (use * for all ports; repeatable)")
	expose := &stringList{}
	forward := &stringList{}
	fs.Var(expose, "expose", "id=host:port service to publish to the phone (repeatable)")
	fs.Var(forward, "forward", "localport=phonehost:port forward (repeatable)")
	controlPort := fs.Uint("control-port", uint(protocolControlPort()), "tailcat control port")
	jsonState := fs.Bool("json", false, "print state changes as JSON lines")
	verbose := fs.Bool("verbose", false, "enable Tailcat networking logs")
	_ = fs.Parse(args)
	*code = resolveCode(*code, *codeFile)

	if *code == "" {
		*code = os.Getenv("TAILCONNECT_CODE")
	}
	if *code == "" {
		if saved, err := loadSavedCode(); err == nil && saved != "" {
			*code = saved
			fmt.Fprintln(os.Stderr, "using saved pairing code")
		}
	}
	if *code == "" {
		fatal(fmt.Errorf("--code, TAILCONNECT_CODE, or `tailconnect save CODE` is required"))
	}

	parsed, err := paircode.ParseLink(*code)
	if err != nil {
		fatal(err)
	}
	if *saveCode {
		if err := savePairingCode(parsed.Code); err != nil {
			fatal(err)
		}
		fmt.Fprintf(os.Stderr, "saved pairing code to %s\n", savedCodePathForDisplay())
	}
	var rules []link.GatewayRule
	for _, raw := range gatewayAllow.values {
		rule, err := link.ParseGatewayRule(raw)
		if err != nil {
			fatal(err)
		}
		rules = append(rules, rule)
	}
	exposes, err := parseExposes(expose.values)
	if err != nil {
		fatal(err)
	}
	forwards, err := parseForwards(forward.values)
	if err != nil {
		fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	watchParent(ctx, *parentPID, stop)

	if *discover != "" {
		for _, e := range exposes {
			if e.ID == "lan-discovery" {
				fatal(fmt.Errorf("service lan-discovery already used by --discover-interface"))
			}
		}
		if len(exposes) >= 32 {
			fatal(fmt.Errorf("no free service slot for LAN discovery"))
		}
		var addr string
		if runtime.GOOS == "android" && os.Getenv("TAILCONNECT_WIFI_INDEX") != "" {
			index, _ := strconv.Atoi(os.Getenv("TAILCONNECT_WIFI_INDEX"))
			addr, err = discovery.StartOnInterface(ctx, &net.Interface{Index: index, Name: *discover}, net.ParseIP(os.Getenv("TAILCONNECT_WIFI_IP")))
		} else {
			addr, err = discovery.Start(ctx, *discover)
		}
		if err != nil {
			fatal(fmt.Errorf("LAN discovery on %s: %w", *discover, err))
		}
		exposes = append(exposes, link.Expose{ID: "lan-discovery", Label: "LAN discovery", Target: addr})
	}
	var jsonMu sync.Mutex
	c, err := link.StartClient(ctx, link.ClientConfig{
		Code:           parsed.Code,
		Name:           *name,
		Expose:         exposes,
		GatewayRules:   rules,
		Forwards:       forwards,
		SOCKSListen:    *socks,
		ControlPort:    uint16(*controlPort),
		Verbose:        *verbose,
		DisableAutoADB: *noAutoADB,
		OnContext: func(ctx protocol.PhoneContext, adb []link.ADBForward) {
			if *jsonState {
				jsonMu.Lock()
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
					"type": "context", "context": ctx, "adb": adb,
				})
				jsonMu.Unlock()
				return
			}
			printContext(ctx, adb)
		},
		OnState: func(state link.ClientState) {
			if *jsonState {
				jsonMu.Lock()
				_ = json.NewEncoder(os.Stdout).Encode(state)
				jsonMu.Unlock()
				return
			}
			fmt.Printf("connected=%v region=%d path=%s agent=%s\n", state.Connected, state.RegionID, state.Path, state.Agent)
		},
	})
	if err != nil {
		fatal(err)
	}
	defer c.Close()
	if *socket != "" {
		err := serveLocal(ctx, *socket, func(q localRequest) (localReply, net.Conn, error) {
			switch q.Op {
			case "status":
				st := c.State()
				return localReply{Agent: &st}, nil, nil
			case "connect":
				conn, err := c.DialHub(q.Peer, q.Target)
				return localReply{}, conn, err
			default:
				return localReply{}, nil, fmt.Errorf("command requires hub")
			}
		})
		if err != nil {
			fatal(err)
		}
	}

	if *jsonState {
		<-ctx.Done()
		return
	}
	fmt.Printf("tailconnect agent %s\n", version)
	if *codeFile == "" {
		fmt.Printf("code: %s\n", paircode.Format(parsed.Code))
	}
	if *socks != "" {
		fmt.Printf("socks: %s\n", *socks)
	}
	for i, f := range forwards {
		fmt.Printf("forward[%d]: %s -> %s\n", i, f.Listen, f.Target)
	}
	for _, e := range exposes {
		fmt.Printf("expose: %s -> %s\n", e.ID, e.Target)
	}
	fmt.Printf("\nCtrl-C disconnects.\n")
	<-ctx.Done()
}

func printContext(ctx protocol.PhoneContext, adb []link.ADBForward) {
	if ctx.Phone != "" {
		fmt.Printf("\nphone: %s", ctx.Phone)
		if ctx.App != "" {
			fmt.Printf(" (app %s)", ctx.App)
		}
		fmt.Println()
	}
	if ctx.Network.Type != "" || ctx.Network.Prefix != "" || ctx.Network.Address != "" {
		fmt.Printf("network: %s", ctx.Network.Type)
		if ctx.Network.Interface != "" {
			fmt.Printf(" %s", ctx.Network.Interface)
		}
		if ctx.Network.Address != "" {
			fmt.Printf(" %s", ctx.Network.Address)
		}
		if ctx.Network.Prefix != "" {
			fmt.Printf(" (%s)", ctx.Network.Prefix)
		}
		if ctx.Network.Gateway != "" {
			fmt.Printf(" gateway %s", ctx.Network.Gateway)
		}
		fmt.Println()
	}
	if len(ctx.Services) > 0 {
		fmt.Println("phone services:")
		for _, svc := range ctx.Services {
			fmt.Printf("  %-12s %-24s %s\n", svc.ID, svc.Label, svc.URL)
		}
	}
	if len(ctx.ADB) > 0 || len(adb) > 0 {
		fmt.Println("wireless debugging:")
		for _, f := range adb {
			if f.Kind == "pair" {
				fmt.Printf("  adb pair %s   -> %s (pairing code required)\n", f.Local, f.Target)
			} else {
				fmt.Printf("  adb connect %s -> %s\n", f.Local, f.Target)
			}
		}
	}
	if len(ctx.Discovered) > 0 {
		fmt.Println("discovered on the phone LAN:")
		for _, svc := range ctx.Discovered {
			fmt.Printf("  %-28s %-22s %s:%d\n", svc.Name, svc.Type, svc.Host, svc.Port)
		}
	}
}

func save(args []string) {
	if len(args) != 1 {
		fatal(fmt.Errorf("usage: tailconnect save CODE"))
	}
	p, err := paircode.ParseLink(args[0])
	if err != nil {
		fatal(err)
	}
	if err := savePairingCode(p.Code); err != nil {
		fatal(err)
	}
	fmt.Printf("saved %s\n", paircode.Format(p.Code))
	fmt.Printf("path: %s\n", savedCodePathForDisplay())
}

func forget(args []string) {
	if len(args) != 0 {
		fatal(fmt.Errorf("usage: tailconnect forget"))
	}
	if err := forgetPairingCode(); err != nil {
		fatal(err)
	}
	fmt.Println("saved pairing code removed")
}

func savedCodePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tailconnect", "pair.json"), nil
}

func savedCodePathForDisplay() string {
	p, err := savedCodePath()
	if err != nil {
		return "(unknown)"
	}
	return p
}

type savedPairing struct {
	Code string `json:"code"`
}

func savePairingCode(code string) error {
	path, err := savedCodePath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(savedPairing{Code: paircode.Format(code)})
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func loadSavedCode() (string, error) {
	path, err := savedCodePath()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var s savedPairing
	if err := json.Unmarshal(b, &s); err != nil {
		return "", err
	}
	return s.Code, nil
}

func forgetPairingCode() error {
	path, err := savedCodePath()
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func parse(args []string) {
	if len(args) != 1 {
		fatal(fmt.Errorf("usage: tailconnect parse CODE"))
	}
	p, err := paircode.ParseLink(args[0])
	if err != nil {
		fatal(err)
	}
	fmt.Printf("code:    %s\n", paircode.Format(p.Code))
	fmt.Printf("link:    %s\n", paircode.Link(p.Code))
	fmt.Printf("secret:  %s\n", p.Secret)
	fmt.Printf("residue: %d\n", p.Residue)
}

type stringList struct{ values []string }

func (s *stringList) String() string { return strings.Join(s.values, ",") }
func (s *stringList) Set(v string) error {
	s.values = append(s.values, v)
	return nil
}

func parseExposes(values []string) ([]link.Expose, error) {
	var out []link.Expose
	for _, v := range values {
		id, target, ok := strings.Cut(v, "=")
		if !ok || strings.TrimSpace(id) == "" || strings.TrimSpace(target) == "" {
			return nil, fmt.Errorf("--expose wants id=host:port, got %q", v)
		}
		out = append(out, link.Expose{ID: strings.TrimSpace(id), Target: strings.TrimSpace(target)})
	}
	return out, nil
}

func parseForwards(values []string) ([]link.Forward, error) {
	var out []link.Forward
	for _, v := range values {
		listen, target, ok := strings.Cut(v, "=")
		if !ok || listen == "" || target == "" {
			return nil, fmt.Errorf("--forward wants localport=phonehost:port, got %q", v)
		}
		if !strings.Contains(listen, ":") {
			listen = "127.0.0.1:" + listen
		}
		out = append(out, link.Forward{Listen: listen, Target: target})
	}
	return out, nil
}

func agentLine(a link.AgentState) string {
	if !a.Connected {
		return "disconnected"
	}
	path := a.Path
	if path == "" {
		path = "connecting"
	}
	return fmt.Sprintf("%s (%s)", a.Name, path)
}

func protocolControlPort() uint16 { return 7000 }

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "tailconnect:", err)
	os.Exit(1)
}
