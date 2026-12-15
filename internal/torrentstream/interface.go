package torrentstream

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/anacrolix/dht/v2"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
)

type socketControl = func(network, address string, conn syscall.RawConn) error

type contextDial = func(context.Context, string, string) (net.Conn, error)

func boundDNSDialer(control socketControl) contextDial {
	dialer := net.Dialer{Control: control}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		server, err := netip.ParseAddrPort(addr)
		if err != nil {
			return nil, err
		}
		if server.Addr().IsLoopback() {
			// Talking to the systemd-resolved stub would let it pick the
			// interface for the external query. Contact an upstream directly.
			return dialUpstreamDNS(ctx, dialer)
		}
		if !server.Addr().IsGlobalUnicast() {
			return nil, errors.New("torrent interface requires a non-loopback DNS server")
		}
		return dialer.DialContext(ctx, network, server.String())
	}
}

func dialUpstreamDNS(ctx context.Context, dialer net.Dialer) (net.Conn, error) {
	file, err := os.Open("/run/systemd/resolve/resolv.conf")
	if err != nil {
		return nil, fmt.Errorf("read upstream DNS servers: %w", err)
	}
	defer file.Close()
	// A TCP handshake lets us skip servers unreachable through this device.
	dialer.Timeout = time.Second
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 || fields[0] != "nameserver" {
			continue
		}
		ip, err := netip.ParseAddr(fields[1])
		if err != nil || !ip.IsGlobalUnicast() {
			continue
		}
		conn, err := dialer.DialContext(ctx, "tcp", netip.AddrPortFrom(ip, 53).String())
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read upstream DNS servers: %w", err)
	}
	return nil, errors.New("no upstream DNS server reachable through torrent interface")
}

type interfaceNetwork struct {
	dialer   net.Dialer
	listener net.ListenConfig
}

func newInterfaceNetwork(name string) (*interfaceNetwork, error) {
	control, err := interfaceSocketControl(name)
	if err != nil {
		return nil, err
	}
	return &interfaceNetwork{
		listener: net.ListenConfig{Control: control},
		dialer: net.Dialer{
			Control: control,
			Resolver: &net.Resolver{
				PreferGo: true,
				Dial:     boundDNSDialer(control),
			},
		},
	}, nil
}

func (n *interfaceNetwork) configure(ctx context.Context, cfg *torrent.ClientConfig) {
	cfg.DisableTCP = true // Replaced by a device-bound TCP listener and dialer.
	cfg.DialForPeerConns = false
	cfg.TrackerDialContext = n.dialer.DialContext
	cfg.HTTPDialContext = n.dialer.DialContext
	cfg.ListenPacket = func(network, addr string) (net.PacketConn, error) {
		return n.listener.ListenPacket(ctx, network, addr)
	}
	cfg.TrackerListenPacket = cfg.ListenPacket
	cfg.DhtStartingNodes = func(network string) dht.StartingNodesGetter {
		return func() ([]dht.Addr, error) { return n.bootstrapDHT(ctx, network) }
	}
	cfg.MetainfoSourcesMerger = func(t *torrent.Torrent, info *metainfo.MetaInfo) error {
		spec, err := torrent.TorrentSpecFromMetaInfoErr(info)
		if err != nil {
			return err
		}
		spec.Trackers = n.resolveUDPTrackers(ctx, spec.Trackers)
		return t.MergeSpec(spec)
	}
}

func (n *interfaceNetwork) addPeerSockets(ctx context.Context, client *torrent.Client) (net.Listener, error) {
	listener, err := n.listener.Listen(ctx, "tcp", net.JoinHostPort("", strconv.Itoa(client.LocalPort())))
	if err != nil {
		return nil, err
	}
	// The built-in uTP listeners use our bound packet sockets. Restore their
	// outgoing dialers after disabling the library's default TCP dialers.
	for _, peerListener := range client.Listeners() {
		if dialer, ok := peerListener.(torrent.Dialer); ok {
			client.AddDialer(numericPeerDialer{dialer})
		}
	}
	client.AddDialer(torrent.NetworkDialer{Network: "tcp", Dialer: &n.dialer})
	client.AddListener(listener)
	return listener, nil
}

type numericPeerDialer struct{ torrent.Dialer }

func (d numericPeerDialer) Dial(ctx context.Context, addr string) (net.Conn, error) {
	// uTP's resolver is internal. Hostname-based peer addresses can instead
	// use the TCP dialer, which resolves them through the bound interface.
	if _, err := netip.ParseAddrPort(addr); err != nil {
		return nil, err
	}
	return d.Dialer.Dial(ctx, addr)
}

func (n *interfaceNetwork) bootstrapDHT(ctx context.Context, network string) ([]dht.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var family string
	switch network {
	case "udp4":
		family = "ip4"
	case "udp6":
		family = "ip6"
	default:
		family = "ip"
	}
	var nodes []dht.Addr
	for _, endpoint := range dht.DefaultGlobalBootstrapHostPorts {
		host, portString, err := net.SplitHostPort(endpoint)
		if err != nil {
			continue
		}
		port, err := strconv.Atoi(portString)
		if err != nil {
			continue
		}
		addresses, err := n.dialer.Resolver.LookupNetIP(ctx, family, host)
		if err != nil {
			continue
		}
		for _, address := range addresses {
			nodes = append(nodes, dht.NewAddr(net.UDPAddrFromAddrPort(netip.AddrPortFrom(address, uint16(port)))))
		}
	}
	if len(nodes) == 0 {
		return nil, errors.New("no DHT bootstrap addresses resolved through torrent interface")
	}
	return nodes, nil
}

// The pinned UDP tracker client resolves names with net.ResolveUDPAddr.
// Give it numeric addresses so those queries use our resolver instead.
func (n *interfaceNetwork) resolveUDPTrackers(ctx context.Context, tiers [][]string) [][]string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	trackers := make([][]string, 0, len(tiers))
	resolved := make(map[string]string)
	for _, tier := range tiers {
		var addrs []string
		for _, raw := range tier {
			addr, ok := resolved[raw]
			if !ok {
				addr = n.resolveUDPTracker(ctx, raw)
				resolved[raw] = addr
			}
			if addr != "" {
				addrs = append(addrs, addr)
			}
		}
		if len(addrs) != 0 {
			trackers = append(trackers, addrs)
		}
	}
	return trackers
}

func (n *interfaceNetwork) resolveUDPTracker(ctx context.Context, raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	var family string
	switch strings.ToLower(u.Scheme) {
	case "udp":
		family = "ip"
	case "udp4":
		family = "ip4"
	case "udp6":
		family = "ip6"
	default:
		return raw
	}
	if _, err := netip.ParseAddr(u.Hostname()); err == nil {
		return raw
	}
	addresses, err := n.dialer.Resolver.LookupNetIP(ctx, family, u.Hostname())
	if err != nil || len(addresses) == 0 {
		return ""
	}
	u.Host = net.JoinHostPort(addresses[0].Unmap().String(), u.Port())
	return u.String()
}
