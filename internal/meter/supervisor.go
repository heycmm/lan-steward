// Package meter restricts the privileged part of the gateway to the configured
// interface, authorized addresses and two nftables sets. No payload is forwarded.
package meter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sys/unix"

	"lansteward/internal/gateway"
)

const MaxPairs = 8192

type Pair struct {
	Client string `json:"client"`
	Remote string `json:"remote"`
}

type Row struct {
	Pair
	Proto      uint8  `json:"proto"`
	ClientPort uint16 `json:"client_port"`
	RemotePort uint16 `json:"remote_port"`
	MAC        string `json:"mac"`
	Bytes      int64  `json:"bytes"`
}

type Sample struct {
	At   int64 `json:"at"`
	OK   bool  `json:"ok"`
	Rows []Row `json:"rows"`
}

func ValidRemote(ip netip.Addr, lan netip.Prefix) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !lan.Contains(ip) && ip.As4()[0] != 0 && ip.As4()[0] < 224
}

func transaction(c gateway.Config, limits restrictions) (string, error) {
	if len(limits.Pairs) > MaxPairs || len(limits.Flows) > MaxFlows {
		return "", errors.New("quota address or connection limit exceeded")
	}
	var b strings.Builder
	b.WriteString("flush set ip lan_steward denied_flows\nflush set ip lan_steward denied_connections\n")
	if len(limits.Pairs) > 0 {
		b.WriteString("add element ip lan_steward denied_flows { ")
		for i, p := range limits.Pairs {
			if !validPair(c, p) {
				return "", errors.New("invalid quota flow scope")
			}
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(p.Client + " . " + p.Remote)
		}
		b.WriteString(" }\n")
	}
	if len(limits.Flows) > 0 {
		b.WriteString("add element ip lan_steward denied_connections { ")
		for i, f := range limits.Flows {
			if !IsValid(c, f) {
				return "", errors.New("invalid quota connection scope")
			}
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s . %s . %d . %d . %d", f.Client, f.Remote, f.Proto, f.ClientPort, f.RemotePort)
		}
		b.WriteString(" }\n")
	}
	return b.String(), nil
}

// Replace all managed elements atomically and check actual kernel contents.
func enforce(parent context.Context, c gateway.Config, limits restrictions) error {
	script, err := transaction(c, limits)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
	defer cancel()
	apply := exec.CommandContext(ctx, "nft", "-f", "-")
	apply.Stdin = strings.NewReader(script)
	if err := apply.Run(); err != nil {
		return fmt.Errorf("nft set replacement: %w", err)
	}
	output, err := exec.CommandContext(ctx, "nft", "-j", "-n", "list", "table", "ip", "lan_steward").Output()
	if err != nil {
		return fmt.Errorf("nft set readback: %w", err)
	}
	return verifyRestrictions(output, limits)
}

func control(ctx context.Context, c gateway.Config, sock *os.File) error {
	reader := bufio.NewScanner(sock)
	reader.Buffer(make([]byte, 4096), 2<<20)
	for reader.Scan() {
		var limits restrictions
		d := json.NewDecoder(bytes.NewReader(reader.Bytes()))
		d.DisallowUnknownFields()
		if err := d.Decode(&limits); err != nil || d.InputOffset() != int64(len(reader.Bytes())) ||
			limits.Pairs == nil || limits.Flows == nil {
			return errors.New("invalid quota control message")
		}
		result := "ok\n"
		if err := enforce(ctx, c, limits); err != nil {
			slog.Error("flow enforcement not confirmed", "error", err, "elements", len(limits.Pairs), "connections", len(limits.Flows))
			result = "error\n"
		} else if err := os.WriteFile("/run/lan-meter-ready", []byte("ready\n"), 0600); err != nil {
			return err
		}
		if _, err := sock.WriteString(result); err != nil {
			return err
		}
	}
	if err := reader.Err(); err != nil {
		return err
	}
	return errors.New("quota control closed")
}

// Supervise spawns an unprivileged control plane and a socket meter. The latter
// receives only network parameters and cannot access the web API's environment.
func Supervise(ctx context.Context, c gateway.Config, backend string) error {
	const helperPath = "PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	if err := gateway.Validate(c); err != nil {
		return err
	}
	if backend != "ebpf" && backend != "packet" {
		return errors.New("STEWARD_METER must be ebpf, packet or off")
	}
	env := []string{helperPath}
	if c.RoutedClient != "" {
		if backend != "packet" {
			return errors.New("routed_client requires STEWARD_METER=packet")
		}
		mac, err := net.ParseMAC(os.Getenv("STEWARD_ROUTER_MAC"))
		if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
			return errors.New("routed_client requires the router MAC resolved by gateway preflight")
		}
		env = append(env, "STEWARD_ROUTED_CLIENT="+c.RoutedClient, "STEWARD_ROUTER_MAC="+hex.EncodeToString(mac))
	}
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return err
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	server := os.NewFile(uintptr(fds[0]), "supervisor")
	client := os.NewFile(uintptr(fds[1]), "quota")
	defer server.Close()
	defer client.Close()
	in, out, err := os.Pipe()
	if err != nil {
		return err
	}
	defer in.Close()
	defer out.Close()
	group, lifetime := errgroup.WithContext(ctx)
	helper := exec.CommandContext(lifetime, "lan-meter", append([]string{backend, c.Interface, c.Address}, c.Clients...)...)
	helper.Stdout, helper.Stderr = out, os.Stderr
	helper.Env = env
	child := exec.CommandContext(lifetime, "su-exec", "10001:10001", "lan-steward", "serve")
	child.Stdin, child.Stdout, child.Stderr = in, os.Stderr, os.Stderr
	child.ExtraFiles = []*os.File{client}
	child.Env = append(os.Environ(), "STEWARD_METER_PIPE=1")
	switch os.Getenv("STEWARD_INSPECT") {
	case "ndpi":
		events, writer, err := os.Pipe()
		if err != nil {
			return err
		}
		defer events.Close()
		child.ExtraFiles = append(child.ExtraFiles, events)
		group.Go(func() error { defer writer.Close(); return watchInspector(lifetime, c, writer, env) })
	case "", "off":
	default:
		return errors.New("STEWARD_INSPECT must be ndpi or off")
	}
	group.Go(func() error {
		defer unix.Shutdown(fds[0], unix.SHUT_RDWR)
		<-lifetime.Done()
		return nil
	})
	for _, cmd := range []*exec.Cmd{helper, child} {
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 4 * time.Second
		group.Go(func() error {
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("%s stopped: %w", cmd.Args[0], err)
			}
			return fmt.Errorf("%s stopped", cmd.Args[0])
		})
	}
	group.Go(func() error { return control(lifetime, c, server) })
	err = group.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// Connect wraps the private descriptor inherited from the supervisor.
func Connect() (net.Conn, error) {
	f := os.NewFile(3, "quota")
	defer f.Close()
	return net.FileConn(f)
}

// A timed-out stream could still deliver an old reply. Discard it, never
// interpret it as the acknowledgement of a subsequent transaction.
func Replace(c net.Conn, pairs []Pair, flows []Flow) (err error) {
	defer func() {
		if err != nil && !errors.Is(err, ErrRejected) {
			err = errors.Join(err, c.Close())
		}
	}()
	if err := c.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return err
	}
	// Always send both lists, including explicit empty lists on release.
	limits := restrictions{Pairs: pairs, Flows: flows}
	if limits.Pairs == nil {
		limits.Pairs = []Pair{}
	}
	if limits.Flows == nil {
		limits.Flows = []Flow{}
	}
	if err := json.NewEncoder(c).Encode(limits); err != nil {
		return err
	}
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return err
	}
	if line == "error\n" {
		return ErrRejected
	}
	if line != "ok\n" {
		return errors.New("unexpected nftables acknowledgement")
	}
	return nil
}

var ErrRejected = errors.New("gateway did not confirm nftables update")
