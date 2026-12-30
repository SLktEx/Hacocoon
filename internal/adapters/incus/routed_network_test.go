package incus

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
)

func TestDirectDevelopmentBridgeAndProxy(t *testing.T) {
	r := &Runtime{}
	ref := "haco-example"
	managed := r.bridgeName(ref)
	r.ConfigureDirectDevelopment(true)
	direct := r.bridgeName(ref)
	if direct == managed || !isEnvironmentBridge(direct) || len(direct) > 15 || !strings.HasPrefix(direct, "hdv") {
		t.Fatal(direct)
	}
	settings, err := r.sandboxProxyConfig(context.Background())
	if err != nil || len(settings) != 0 || settings == nil {
		t.Fatalf("unexpected guest proxy settings %v: %v", settings, err)
	}
	r.ConfigureDirectDevelopment(false)
	if r.bridgeName(ref) != managed || r.DirectDevelopment() {
		t.Fatal("managed mode was not restored")
	}
}

func TestEnvironmentBridgeNameIsDeterministicAndLinuxSafe(t *testing.T) {
	first := environmentBridgeName("haco-alpha")
	again := environmentBridgeName("haco-alpha")
	other := environmentBridgeName("haco-beta")
	if first != again {
		t.Fatalf("bridge name is not deterministic: %q != %q", first, again)
	}
	if first == other {
		t.Fatalf("different refs unexpectedly share bridge %q", first)
	}
	if !strings.HasPrefix(first, sandboxRoutedHostPrefix) {
		t.Fatalf("bridge %q does not use Hacocoon prefix %q", first, sandboxRoutedHostPrefix)
	}
	if len(first) > 15 {
		t.Fatalf("bridge %q exceeds Linux IFNAMSIZ payload limit", first)
	}
}

func TestEnvironmentBridgeMACIsDeterministicLocalUnicast(t *testing.T) {
	first := environmentBridgeMAC("haco-alpha")
	again := environmentBridgeMAC("haco-alpha")
	other := environmentBridgeMAC("haco-beta")
	if first != again || first == other {
		t.Fatalf("unexpected Environment MAC identities: first=%q again=%q other=%q", first, again, other)
	}
	if !strings.HasPrefix(first, "02:") {
		t.Fatalf("Environment MAC %q is not locally administered unicast", first)
	}
}

func TestRoutedSandboxGuardTableIsDeterministic(t *testing.T) {
	first := routedSandboxGuardTable("haco-alpha")
	again := routedSandboxGuardTable("haco-alpha")
	other := routedSandboxGuardTable("haco-beta")
	if first != again || first == other || !strings.HasPrefix(first, sandboxRoutedGuardPrefix) {
		t.Fatalf("unexpected guard names: first=%q again=%q other=%q", first, again, other)
	}
}

func TestVerifyRoutedSandboxFirewall(t *testing.T) {
	managed := `table inet hacocoon_sandbox {
	chain input {
		type filter hook input priority -200; policy accept;
		iifname "hbr*" ct state established,related accept
		iifname "hbr*" udp sport 68 udp dport 67 accept
		iifname "hbr*" ip daddr 169.254.254.1 tcp dport 18080 accept
		iifname "hbr*" drop
	}
	chain forward {
		type filter hook forward priority -200; policy accept;
		iifname "hbr*" ip daddr 255.255.255.255 udp sport 68 udp dport 67 accept
		oifname "hbr*" udp sport 67 udp dport 68 accept
		iifname "hbr*" drop
		oifname "hbr*" drop
	}
}`
	if err := verifyRoutedSandboxFirewall(managed); err != nil {
		t.Fatalf("managed Environment bridge firewall rejected: %v", err)
	}
	for _, unsafe := range []string{
		strings.Replace(managed, `oifname "hbr*" drop`, "", 1),
		strings.Replace(managed, `iifname "hbr*" ct state established,related accept`, "", 1),
		strings.Replace(managed, `iifname "hbr*" udp sport 68 udp dport 67 accept`, `iifname "hbr*" udp accept`, 1),
		strings.Replace(managed, `iifname "hbr*" ip daddr 255.255.255.255 udp sport 68 udp dport 67 accept`, `iifname "hbr*" udp accept`, 1),
		strings.Replace(managed, `oifname "hbr*" udp sport 67 udp dport 68 accept`, `oifname "hbr*" udp accept`, 1),
	} {
		if err := verifyRoutedSandboxFirewall(unsafe); !errors.Is(err, core.ErrIncompatibleState) {
			t.Fatalf("unsafe firewall error = %v, want ErrIncompatibleState\n%s", err, unsafe)
		}
	}
}

func TestVerifyEnvironmentSourceGuard(t *testing.T) {
	iface := environmentBridgeName("haco-alpha")
	mac := environmentBridgeMAC("haco-alpha")
	subnet := "10.240.0.0/24"
	managed := `table inet haco_guard_example {
	chain prerouting {
		type filter hook prerouting priority raw; policy accept;
		iifname "` + iface + `" ether saddr != ` + mac + ` drop
		iifname "` + iface + `" ip saddr 0.0.0.0 udp sport 68 udp dport 67 accept
		iifname "` + iface + `" ip saddr != ` + subnet + ` drop
	}
}`
	if err := verifyRoutedSandboxSourceGuard(managed, iface, subnet); err != nil {
		t.Fatalf("managed Environment source guard rejected: %v", err)
	}
	for _, unsafe := range []string{
		strings.Replace(managed, mac, "02:00:00:00:00:01", 1),
		strings.Replace(managed, subnet, "10.241.0.0/24", 1),
		strings.Replace(managed, "ip saddr 0.0.0.0 udp sport 68 udp dport 67 accept", "ip saddr 0.0.0.0 accept", 1),
		strings.Replace(managed, "drop", "accept", 1),
	} {
		if err := verifyRoutedSandboxSourceGuard(unsafe, iface, subnet); !errors.Is(err, core.ErrIncompatibleState) {
			t.Fatalf("unsafe source guard error = %v, want ErrIncompatibleState\n%s", err, unsafe)
		}
	}
}

type firewallInstallCase struct {
	name     string
	want     error
	rollback bool
}

func TestSandboxFirewallInstallationRollsBackOnlyItsOwnTable(t *testing.T) {
	for _, tc := range []firewallInstallCase{
		{"concurrent-create", nil, false}, {"unconfirmed-create", core.ErrRuntimeUnavailable, false},
		{"interrupted-configuration", context.Canceled, true}, {"verification-unavailable", core.ErrRuntimeUnavailable, true},
		{"verification-drift", core.ErrIncompatibleState, true},
	} {
		t.Run(tc.name, tc.check)
	}
}

func (tc firewallInstallCase) check(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := nftTestTable{t: t, scenario: tc.name, name: sandboxRoutedFirewallTable, cancel: cancel}
	r := New(&fakeRunner{run: f.runFirewall})
	err := r.ensureRoutedSandboxFirewall(ctx)
	if !errors.Is(err, tc.want) || (f.deleted == 1) != tc.rollback || f.deleted > 1 {
		t.Fatalf("install error=%v, rollbacks=%d; want %v, rollback=%t", err, f.deleted, tc.want, tc.rollback)
	}
}

type nftTestTable struct {
	t               *testing.T
	scenario, name  string
	cancel          context.CancelFunc
	listed, deleted int
}

func (f *nftTestTable) requireTable(cmd string, args []string) {
	f.t.Helper()
	if cmd != "sudo" || len(args) < 7 || !slices.Equal(args[:3], []string{"-n", "--", "nft"}) || args[5] != sandboxRoutedFirewallFamily || args[6] != f.name {
		f.t.Fatalf("unexpected table command %s %v", cmd, args)
	}
}

func (f *nftTestTable) delete(ctx context.Context, args []string) {
	f.t.Helper()
	if args[4] != "table" || ctx.Err() != nil {
		f.t.Fatal("rollback used canceled context or wrong target", args, ctx.Err())
	}
	f.deleted++
}

func (f *nftTestTable) runFirewall(ctx context.Context, _ int, cmd string, args []string) (host.Result, error) {
	f.requireTable(cmd, args)
	switch args[3] {
	case "list":
		return f.listFirewall()
	case "add":
		return f.add(ctx, args[4])
	case "delete":
		f.delete(ctx, args)
	default:
		f.t.Fatalf("unexpected firewall command %v", args)
	}
	return host.Result{}, nil
}

func (f *nftTestTable) listFirewall() (host.Result, error) {
	f.listed++
	if f.listed == 1 {
		return host.Result{Stderr: "not found"}, core.ErrNotFound
	}
	switch f.scenario {
	case "unconfirmed-create", "verification-unavailable":
		return host.Result{}, core.ErrRuntimeUnavailable
	case "verification-drift":
		return host.Result{Stdout: "table inet hacocoon_sandbox {}"}, nil
	default:
		return managedRoutedFirewallResult(), nil
	}
}

func (f *nftTestTable) add(ctx context.Context, object string) (host.Result, error) {
	switch f.scenario {
	case "concurrent-create", "unconfirmed-create", "cannot-create":
		if object == "table" {
			return host.Result{}, core.ErrRuntimeUnavailable
		}
	case "interrupted-configuration", "failed-rule":
		if object == "rule" {
			f.cancel()
			return host.Result{}, ctx.Err()
		}
	}
	return host.Result{}, nil
}

type guardLifecycleCase struct {
	name                          string
	remove                        bool
	want                          error
	deletedTables, deletedBridges int
}

func TestEnvironmentGuardCreationAndRemovalRespectInspectionFailures(t *testing.T) {
	for _, tc := range []guardLifecycleCase{
		{"cannot-inspect", false, core.ErrRuntimeUnavailable, 0, 0},
		{"cannot-create", false, core.ErrRuntimeUnavailable, 0, 0},
		{"failed-rule", false, context.Canceled, 1, 0},
		{"cannot-inspect-for-removal", true, core.ErrRuntimeUnavailable, 0, 0},
		{"cannot-delete-guard", true, core.ErrRuntimeUnavailable, 1, 0},
		{"bridge-still-exists", true, core.ErrStorageBusy, 0, 1},
	} {
		t.Run(tc.name, tc.check)
	}
}

func (tc guardLifecycleCase) check(t *testing.T) {
	const ref = "haco-demo"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := guardTestNetwork{nftTestTable: nftTestTable{t: t, scenario: tc.name, name: routedSandboxGuardTable(ref), cancel: cancel}, bridge: environmentBridgeName(ref)}
	r := New(&fakeRunner{run: f.run})
	var err error
	if tc.remove {
		err = r.removeRoutedSandboxSourceGuard(ctx, ref)
	} else {
		err = r.ensureRoutedSandboxSourceGuard(ctx, ref, "10.240.0.0/24")
	}
	if !errors.Is(err, tc.want) || f.deleted != tc.deletedTables || f.deletedBridges != tc.deletedBridges {
		t.Fatalf("guard error=%v, table deletes=%d, bridge deletes=%d; want %v, %d, %d", err, f.deleted, f.deletedBridges, tc.want, tc.deletedTables, tc.deletedBridges)
	}
}

type guardTestNetwork struct {
	nftTestTable
	bridge         string
	deletedBridges int
}

func (f *guardTestNetwork) run(ctx context.Context, _ int, cmd string, args []string) (host.Result, error) {
	if cmd == "incus" {
		return f.runBridge(args)
	}
	f.requireTable(cmd, args)
	switch args[3] {
	case "list":
		return f.listGuard()
	case "add":
		return f.add(ctx, args[4])
	case "delete":
		f.delete(ctx, args)
		if f.scenario == "cannot-delete-guard" {
			return host.Result{}, core.ErrRuntimeUnavailable
		}
	default:
		f.t.Fatalf("unexpected guard command %v", args)
	}
	return host.Result{}, nil
}

func (f *guardTestNetwork) runBridge(args []string) (host.Result, error) {
	if slices.Equal(args, []string{"network", "delete", f.bridge, "--project", sandboxBridgeResourceProject}) {
		f.deletedBridges++
		return host.Result{}, core.ErrStorageBusy
	}
	if !slices.Equal(args, []string{"network", "show", f.bridge, "--project", sandboxBridgeResourceProject}) {
		f.t.Fatal("unexpected bridge command", args)
	}
	return host.Result{Stdout: "managed: true"}, nil
}

func (f *guardTestNetwork) listGuard() (host.Result, error) {
	switch f.scenario {
	case "cannot-inspect", "cannot-inspect-for-removal":
		return host.Result{}, core.ErrRuntimeUnavailable
	case "cannot-delete-guard":
		return managedRoutedSourceGuardResult(f.name), nil
	default:
		return host.Result{Stderr: "not found"}, core.ErrNotFound
	}
}

type proxyAddressCase struct {
	name        string
	want        error
	adds, reads int
}

func TestRoutedProxyRequiresAnObservedLoopbackAddress(t *testing.T) {
	for _, tc := range []proxyAddressCase{
		{"other-interface", core.ErrIncompatibleState, 0, 0}, {"lost-add-reply", nil, 1, 2},
		{"failed-add", core.ErrRuntimeUnavailable, 1, 1}, {"missing-after-add", core.ErrIncompatibleState, 1, 1},
		{"cannot-confirm", core.ErrRuntimeUnavailable, 1, 1},
	} {
		t.Run(tc.name, tc.check)
	}
}

func (tc proxyAddressCase) check(t *testing.T) {
	f := proxyAddressFixture{t: t, scenario: tc.name}
	r := New(&fakeRunner{run: f.run})
	err := r.ensureRoutedProxyAddress(context.Background())
	if !errors.Is(err, tc.want) || f.adds != tc.adds || f.reads != tc.reads {
		t.Fatalf("address error=%v, adds=%d, verification reads=%d; want %v, %d, %d", err, f.adds, f.reads, tc.want, tc.adds, tc.reads)
	}
}

type proxyAddressFixture struct {
	t           *testing.T
	scenario    string
	adds, reads int
}

func (f *proxyAddressFixture) run(_ context.Context, _ int, cmd string, args []string) (host.Result, error) {
	const address = "1: lo inet " + sandboxRoutedProxyIPv4 + "/32 scope host lo"
	switch {
	case cmd == "ip" && slices.Equal(args, []string{"-o", "-4", "address", "show"}):
		if f.scenario == "other-interface" {
			return host.Result{Stdout: strings.ReplaceAll(address, "lo", "eth0")}, nil
		}
	case cmd == "sudo" && slices.Equal(args, []string{"-n", "--", "ip", "address", "add", sandboxRoutedProxyIPv4 + "/32", "dev", "lo"}):
		f.adds++
		if f.scenario == "lost-add-reply" || f.scenario == "failed-add" {
			return host.Result{}, core.ErrRuntimeUnavailable
		}
	case cmd == "ip" && slices.Equal(args, []string{"-o", "-4", "address", "show", "dev", "lo"}):
		f.reads++
		switch f.scenario {
		case "cannot-confirm":
			return host.Result{}, core.ErrRuntimeUnavailable
		case "lost-add-reply":
			return host.Result{Stdout: address}, nil
		}
	default:
		f.t.Fatalf("unexpected network change %s %v", cmd, args)
	}
	return host.Result{}, nil
}
