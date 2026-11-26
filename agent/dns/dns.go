package dns

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"

	"github.com/miekg/dns"
	"github.com/vishvananda/netlink"

	"github.com/bitomia/realm/agent/db"
)

// The agent DNS server listens on:
//   - all address on hostPort, to query it from the host
//     (dig @127.0.0.1 -p 15353 <load>.realm)
//   - port 53 of Address, where containers send their queries
const (
	hostPort  = 15353
	ifaceName = "realm-dns0"
)

var Address = net.IPv4(169, 254, 53, 53)

// listener is a DNS server on one address, over UDP and TCP.
type listener struct {
	udp *dns.Server
	tcp *dns.Server
}

var (
	listeners []*listener
	serverMu  sync.Mutex
	enabled   bool
)

func IsEnabled() bool {
	serverMu.Lock()
	defer serverMu.Unlock()

	return enabled
}

func forwardRequest(w dns.ResponseWriter, r *dns.Msg) {
	client := new(dns.Client)

	response, _, err := client.Exchange(r, "8.8.8.8:53")
	if err != nil {
		slog.Error("Failed to forward query to 8.8.8.8", "error", err)
		return
	}

	err = w.WriteMsg(response)
	if err != nil {
		slog.Error("Failed to send response to client", "error", err)
	}
}

func replyRealmDomainRequest(q *dns.Question, w dns.ResponseWriter, r *dns.Msg) {
	if q.Qtype == dns.TypeAAAA {
		// Skip ipv6 resolutions
		m := new(dns.Msg)
		m.SetReply(r)
		_ = w.WriteMsg(m)
		return
	}

	switch q.Qtype {
	case dns.TypeA:
		database := db.GetDB()

		containerName := q.Name[:len(q.Name)-len(".realm.")]
		key := containerNameToKey(containerName)
		value, err := database.GetDNSRecord(key)
		if err == nil && len(value) > 0 {
			rr := &dns.A{
				Hdr: dns.RR_Header{
					Name:   q.Name,
					Rrtype: dns.TypeA,
					Class:  dns.ClassINET,
					Ttl:    0,
				},
				A: net.ParseIP(value),
			}
			msg := new(dns.Msg)
			msg.SetReply(r)
			msg.Answer = append(msg.Answer, rr)
			err = w.WriteMsg(msg)
			if err != nil {
				slog.Error("Failed to send response", "error", err)
			}
		} else {
			m := new(dns.Msg)
			m.SetReply(r)                // Copy the query header
			m.Rcode = dns.RcodeNameError // NXDOMAIN
			err := w.WriteMsg(m)
			if err != nil {
				slog.Error("Failed to write message", "error", err)
			}
		}
	}
}

func containerNameToKey(containerName string) string {
	return fmt.Sprintf("realm:dns:%s", containerName)
}

func HandleDNSRequest(w dns.ResponseWriter, r *dns.Msg) {
	for _, q := range r.Question {
		if strings.HasSuffix(q.Name, ".realm.") {
			replyRealmDomainRequest(&q, w, r)
		} else {
			forwardRequest(w, r)
		}
	}
}

func RegisterContainerDNS(containerName string, ip net.IPNet) error {
	slog.Info("RegisterContainerDNS", "container", containerName, "ip", ip)

	database := db.GetDB()

	key := fmt.Sprintf("realm:dns:%s", containerName)
	return database.SetDNSRecord(key, ip.IP.String())
}

func UnregisterContainerDNS(containerName string) error {
	database := db.GetDB()

	key := containerNameToKey(containerName)
	return database.DeleteDNSRecord(key)
}

func listen(addr string) (*listener, error) {
	ctx := context.Background()
	lc := &net.ListenConfig{}
	pc, err := lc.ListenPacket(ctx, "udp", addr)
	if err != nil {
		return nil, err
	}

	l, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		_ = pc.Close()
		return nil, err
	}

	// Wait for both servers to be serving
	started := make(chan struct{}, 2)
	failed := make(chan error, 2)
	notify := func() { started <- struct{}{} }
	ln := &listener{
		udp: &dns.Server{PacketConn: pc, Net: "udp", NotifyStartedFunc: notify},
		tcp: &dns.Server{Listener: l, Net: "tcp", NotifyStartedFunc: notify},
	}

	for _, srv := range []*dns.Server{ln.udp, ln.tcp} {
		go func() {
			if err := srv.ActivateAndServe(); err != nil {
				slog.Error("DNS server stopped", "addr", addr, "net", srv.Net, "error", err)
				failed <- err
			}
		}()
	}
	for range 2 {
		select {
		case <-started:
		case err := <-failed:
			_ = ln.shutdown(ctx)
			_ = pc.Close()
			_ = l.Close()
			return nil, err
		}
	}

	slog.Info("DNS server listening", "addr", addr)
	return ln, nil
}

func (ln *listener) shutdown(ctx context.Context) error {
	return errors.Join(ln.udp.ShutdownContext(ctx), ln.tcp.ShutdownContext(ctx))
}

func setupInterface() error {
	link, err := netlink.LinkByName(ifaceName)
	if err != nil {
		if _, ok := errors.AsType[netlink.LinkNotFoundError](err); !ok {
			return err
		}

		link = &netlink.Dummy{Name: ifaceName}
		if err := netlink.LinkAdd(link); err != nil {
			return fmt.Errorf("failed to create %s: %w", ifaceName, err)
		}
	}

	addr := &netlink.Addr{IPNet: &net.IPNet{IP: Address, Mask: net.CIDRMask(32, 32)}}
	if err := netlink.AddrReplace(link, addr); err != nil {
		return fmt.Errorf("failed to add %s to %s: %w", Address, ifaceName, err)
	}

	return netlink.LinkSetUp(link)
}

func Initialize() error {
	serverMu.Lock()
	defer serverMu.Unlock()
	enabled = false

	dns.HandleFunc(".", HandleDNSRequest)

	if err := setupInterface(); err != nil {
		return fmt.Errorf("DNS interface: %w", err)
	}

	for _, addr := range []string{fmt.Sprintf(":%d", hostPort), net.JoinHostPort(Address.String(), "53")} {
		ln, err := listen(addr)
		if err != nil {
			return fmt.Errorf("DNS server on %s: %w", addr, err)
		}
		listeners = append(listeners, ln)
	}

	enabled = true
	return nil
}

func Shutdown(ctx context.Context) error {
	serverMu.Lock()
	defer serverMu.Unlock()

	var errs []error
	for _, ln := range listeners {
		errs = append(errs, ln.shutdown(ctx))
	}
	listeners = nil

	slog.Info("DNS servers stopped")
	return errors.Join(errs...)
}
