//go:build !android

package torrentstream

import (
	"context"
	"encoding/binary"
	"net"
	"net/url"
	"strconv"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestTorrentInterfaceUDPTrackerHostname(t *testing.T) {
	tracker, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tracker.Close()
	port := strconv.Itoa(tracker.LocalAddr().(*net.UDPAddr).Port)
	const hostname = "tracker.invalid"
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&tr=" +
		url.QueryEscape("udp4://"+hostname+":"+port+"/announce")
	network, err := newInterfaceNetwork("lo")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dnsAddr := serveTestDNS(t, ctx, hostname)
	dnsDialer := net.Dialer{Control: network.listener.Control}
	network.dialer.Resolver.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dnsDialer.DialContext(ctx, network, dnsAddr)
	}
	cfg := localConfig()
	cfg.DisableTrackers = false
	cfg.DisableUTP = false
	session, err := openSession(ctx, magnet, nil, cfg, network)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	deadline, _ := ctx.Deadline()
	if err := tracker.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var packet [64]byte
	count, _, err := tracker.ReadFromUDP(packet[:])
	if err != nil {
		t.Fatalf("UDP tracker received no connection request: %v", err)
	}
	if count != 16 || binary.BigEndian.Uint64(packet[:8]) != 0x41727101980 ||
		binary.BigEndian.Uint32(packet[8:12]) != 0 {
		t.Fatalf("invalid UDP tracker connection request: %x", packet[:count])
	}
}

func serveTestDNS(t *testing.T, ctx context.Context, hostname string) string {
	t.Helper()
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Close() })
	deadline, _ := ctx.Deadline()
	if err := server.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	go func() {
		var packet [512]byte
		count, peer, err := server.ReadFromUDP(packet[:])
		if err != nil {
			return
		}
		var msg dnsmessage.Message
		if msg.Unpack(packet[:count]) != nil || len(msg.Questions) != 1 {
			return
		}
		question := msg.Questions[0]
		if question.Type != dnsmessage.TypeA || question.Name.String() != hostname+"." {
			return
		}
		msg.Header.Response = true
		msg.Header.RecursionAvailable = true
		msg.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 60},
			Body:   &dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}},
		}}
		response, err := msg.Pack()
		if err == nil {
			_, _ = server.WriteToUDP(response, peer)
		}
	}()
	return server.LocalAddr().String()
}
