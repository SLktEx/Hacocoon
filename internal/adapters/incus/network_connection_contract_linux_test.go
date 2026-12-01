//go:build linux

package incus

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"reflect"
	"syscall"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
	"golang.org/x/sys/unix"
)

func TestExternalAndHostServicesClassifyAddressesBeforeDial(t *testing.T) {
	r := New(&fakeRunner{})
	ctx := context.Background()
	for _, value := range []string{"0.0.0.0", "127.0.0.1", "169.254.1.2", "::ffff:192.0.2.1", "fe80::1%lo", "ff02::1"} {
		if err := r.ExternalNetworkAddress(ctx, netip.MustParseAddr(value)); !errors.Is(err, core.ErrPolicyDenied) {
			t.Fatalf("external address %s: %v", value, err)
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1"} {
		if err := r.HostNetworkAddress(ctx, netip.MustParseAddr(ip)); err != nil {
			t.Fatalf("registered host loopback %s: %v", ip, err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, ip := range []string{"192.0.2.1", "127.0.0.1"} {
		if err := r.HostNetworkAddress(canceled, netip.MustParseAddr(ip)); !errors.Is(err, context.Canceled) {
			t.Fatal(ip, err)
		}
	}
}

func TestDevelopmentDialRequiresAnUnambiguousObservedRoute(t *testing.T) {
	target := netip.MustParseAddr("127.0.0.1")
	for _, tc := range []struct {
		name              string
		route             host.Result
		providerErr, want error
	}{
		{"unavailable", host.Result{}, io.ErrClosedPipe, core.ErrRuntimeUnavailable},
		{"truncated", host.Result{StdoutTruncated: true}, nil, core.ErrRuntimeUnavailable},
		{"malformed", host.Result{Stdout: "no route"}, nil, core.ErrIncompatibleState},
		{"empty", host.Result{Stdout: "[]"}, nil, core.ErrIncompatibleState},
		{"ambiguous", host.Result{Stdout: `[{"dev":"lo"},{"dev":"lo"}]`}, nil, core.ErrIncompatibleState},
		{"device disappeared", host.Result{Stdout: `[{"dev":"haco-missing"}]`}, nil, core.ErrPolicyDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{run: func(_ context.Context, _ int, command string, args []string) (host.Result, error) {
				if command != "ip" || !reflect.DeepEqual(args, []string{"-json", "route", "get", target.String()}) {
					t.Fatal(command, args)
				}
				return tc.route, tc.providerErr
			}}
			conn, err := New(runner).DialDevelopmentNetwork(context.Background(), target, "tcp", 80, true)
			if conn != nil || !errors.Is(err, tc.want) || len(runner.calls) != 1 {
				t.Fatal(conn, err, runner.calls)
			}
		})
	}
}

func TestNetworkDialRejectsInvalidRequestsBeforeProviderAccess(t *testing.T) {
	runner := &fakeRunner{}
	r := New(runner)
	ctx := context.Background()
	for _, tc := range []struct {
		proto string
		port  int
	}{{"icmp", 80}, {"tcp", 0}, {"udp", 65536}} {
		if _, err := r.DialDevelopmentNetwork(ctx, netip.MustParseAddr("127.0.0.1"), tc.proto, tc.port, true); !errors.Is(err, core.ErrInvalidArgument) {
			t.Fatal(tc, err)
		}
		if _, err := r.DialEnvironmentNetwork(ctx, "haco-demo", "", tc.proto, tc.port); !errors.Is(err, core.ErrInvalidArgument) {
			t.Fatal(tc, err)
		}
	}
	if _, err := r.DialDevelopmentNetwork(ctx, netip.MustParseAddr("127.0.0.1"), "tcp", 80, false); !errors.Is(err, core.ErrPolicyDenied) {
		t.Fatal("external service selected a host address", err)
	}
	if _, err := r.DialEnvironmentTCP(ctx, "haco-demo", "", "192.0.2.1", 80); !errors.Is(err, core.ErrInvalidArgument) {
		t.Fatal("non-loopback environment forward", err)
	}
	if _, err := r.DialEnvironmentTCP(ctx, "haco-demo", "", "127.0.0.1", 80); !errors.Is(err, core.ErrInvalidArgument) {
		t.Fatal("missing creation identity", err)
	}
	if len(runner.calls) != 0 {
		t.Fatal(runner.calls)
	}
}

func TestNetworkPIDRequiresRunningManagedEnvironment(t *testing.T) {
	runner := &fakeRunner{}
	r := New(runner)
	for _, ref := range []string{"", trustedHostName} {
		if pid, err := r.networkInstancePID(context.Background(), ref); pid != 0 || !errors.Is(err, core.ErrInvalidArgument) {
			t.Fatal(ref, pid, err)
		}
	}
	if len(runner.calls) != 0 {
		t.Fatal(runner.calls)
	}
	for _, tc := range []struct {
		name, state       string
		truncated         bool
		providerErr, want error
		pid               int
	}{
		{"unavailable", "", false, io.ErrClosedPipe, core.ErrRuntimeUnavailable, 0},
		{"truncated", `{"pid":123,"status":"Running"}`, true, nil, core.ErrRuntimeUnavailable, 0},
		{"malformed", "?", false, nil, core.ErrCapabilityStale, 0},
		{"init", `{"pid":1,"status":"Running"}`, false, nil, core.ErrCapabilityStale, 0},
		{"stopped", `{"pid":123,"status":"Stopped"}`, false, nil, core.ErrCapabilityStale, 0},
		{"running", `{"pid":123,"status":"Running"}`, false, nil, nil, 123},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner.run = func(_ context.Context, _ int, command string, args []string) (host.Result, error) {
				if command != "incus" || !reflect.DeepEqual(args, []string{"query", "/1.0/instances/haco-demo/state?project=hacocoon"}) {
					t.Fatal(command, args)
				}
				return host.Result{Stdout: tc.state, StdoutTruncated: tc.truncated}, tc.providerErr
			}
			pid, err := r.networkInstancePID(context.Background(), "haco-demo")
			if !errors.Is(err, tc.want) || pid != tc.pid {
				t.Fatal(pid, err)
			}
		})
	}
}

func TestDevelopmentTCPBindsToSelectedLoopbackService(t *testing.T) {
	if _, err := net.InterfaceByName("lo"); errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skip("network interface inspection is unavailable", err)
	} else if err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if errors.Is(err, syscall.EPERM) {
		t.Skip("local sockets unavailable", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	runner := &fakeRunner{run: func(context.Context, int, string, []string) (host.Result, error) {
		return host.Result{Stdout: `[{"dev":"lo"}]`}, nil
	}}
	conn, err := New(runner).DialDevelopmentNetwork(ctx, netip.MustParseAddr("127.0.0.1"), "tcp", listener.Addr().(*net.TCPAddr).Port, true)
	if errors.Is(err, syscall.EPERM) {
		t.Skip("device-bound sockets unavailable", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	peer, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = peer.Close() }()
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(conn, "route"); err != nil {
		t.Fatal(err)
	}
	var data [5]byte
	if _, err = io.ReadFull(peer, data[:]); err != nil || string(data[:]) != "route" {
		t.Fatal(data, err)
	}
}

func TestNetworkSocketWritesReachLoopbackPeer(t *testing.T) {
	for _, ip := range []string{"127.0.0.1", "::1"} {
		address := netip.AddrPortFrom(netip.MustParseAddr(ip), 0)
		t.Run("tcp/"+ip, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(address))
			checkLoopbackListener(t, err)
			defer func() { _ = listener.Close() }()
			deadline := writeLoopbackMarker(t, "tcp", listener.Addr())
			if err := listener.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			peer, err := listener.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = peer.Close() }()
			if err := peer.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			requireLoopbackMarker(t, peer)
		})
		t.Run("udp/"+ip, func(t *testing.T) {
			peer, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(address))
			checkLoopbackListener(t, err)
			defer func() { _ = peer.Close() }()
			deadline := writeLoopbackMarker(t, "udp", peer.LocalAddr())
			if err := peer.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			requireLoopbackMarker(t, peer)
		})
	}
}

func checkLoopbackListener(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EPERM) {
		t.Skip("loopback unavailable", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func writeLoopbackMarker(t *testing.T, protocol string, local net.Addr) time.Time {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn, err := dialSocketInCurrentNamespace(ctx, protocol, netip.MustParseAddrPort(local.String()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, "local"); err != nil {
		t.Fatal(err)
	}
	return deadline
}

func requireLoopbackMarker(t *testing.T, peer io.Reader) {
	t.Helper()
	var contents [5]byte
	if _, err := io.ReadFull(peer, contents[:]); err != nil || string(contents[:]) != "local" {
		t.Fatal(contents, err)
	}
}

func TestNetworkSocketPreservesRefusalAndCancellation(t *testing.T) {
	// Reserve an ephemeral TCP port without listening, so another process cannot
	// claim it between fixture setup and the connection attempt.
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if errors.Is(err, syscall.EPERM) {
		t.Skip("local sockets unavailable", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); err != nil {
		t.Fatal(err)
	}
	bound, err := unix.Getsockname(fd)
	if err != nil {
		t.Fatal(err)
	}
	target := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(bound.(*unix.SockaddrInet4).Port))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if conn, err := dialSocketInCurrentNamespace(ctx, "tcp", target); conn != nil || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatal(conn, err)
	}
	cancel()
	if conn, err := dialSocketInCurrentNamespace(ctx, "udp", target); conn != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(conn, err)
	}
}

func TestEnvironmentDialRequiresCurrentProviderIdentityAndLivePID(t *testing.T) {
	const instance = "env-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, tc := range []struct {
		name, identity, state string
		want                  error
		calls                 int
	}{
		{"changed creation", "env-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "", core.ErrCapabilityStale, 1},
		{"stopped", instance, `{"pid":2,"status":"Stopped"}`, core.ErrCapabilityStale, 2},
		{"missing process", instance, `{"pid":2147483647,"status":"Running"}`, core.ErrCapabilityStale, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{run: func(_ context.Context, i int, command string, args []string) (host.Result, error) {
				if command != "incus" {
					t.Fatal(command)
				}
				switch args[0] {
				case "config":
					return host.Result{Stdout: tc.identity}, nil
				case "query":
					return host.Result{Stdout: tc.state}, nil
				default:
					t.Fatal(i, args)
					return host.Result{}, nil
				}
			}}
			conn, err := New(runner).DialEnvironmentTCP(context.Background(), "haco-demo", instance, "127.0.0.1", 80)
			if conn != nil || !errors.Is(err, tc.want) || len(runner.calls) != tc.calls {
				t.Fatal(conn, err, runner.calls)
			}
		})
	}
}
