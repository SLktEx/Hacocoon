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

func TestSandboxFirewallInstallationRollsBackOnlyItsOwnTable(t *testing.T) {
	for _, tc := range []struct {
		name     string
		want     error
		rollback bool
	}{
		{"concurrent-create", nil, false}, {"unconfirmed-create", core.ErrRuntimeUnavailable, false},
		{"interrupted-configuration", context.Canceled, true}, {"verification-unavailable", core.ErrRuntimeUnavailable, true},
		{"verification-drift", core.ErrIncompatibleState, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			listed, deleted := 0, 0
			r := New(&fakeRunner{run: func(runCtx context.Context, _ int, cmd string, args []string) (host.Result, error) {
				if cmd != "sudo" || len(args) < 7 || !slices.Equal(args[:3], []string{"-n", "--", "nft"}) || args[5] != sandboxRoutedFirewallFamily || args[6] != sandboxRoutedFirewallTable {
					t.Fatalf("unexpected table command %s %v", cmd, args)
				}
				switch args[3] {
				case "list":
					listed++
					if listed == 1 {
						return host.Result{Stderr: "not found"}, core.ErrNotFound
					}
					switch tc.name {
					case "unconfirmed-create", "verification-unavailable":
						return host.Result{}, core.ErrRuntimeUnavailable
					case "verification-drift":
						return host.Result{Stdout: "table inet hacocoon_sandbox {}"}, nil
					}
					return managedRoutedFirewallResult(), nil
				case "add":
					if args[4] == "table" && (tc.name == "concurrent-create" || tc.name == "unconfirmed-create") {
						return host.Result{}, core.ErrRuntimeUnavailable
					}
					if args[4] == "rule" && tc.name == "interrupted-configuration" {
						cancel()
						return host.Result{}, runCtx.Err()
					}
				case "delete":
					if args[4] != "table" || runCtx.Err() != nil {
						t.Fatal("rollback used canceled context or wrong target", args)
					}
					deleted++
				default:
					t.Fatalf("unexpected command %v", args)
				}
				return host.Result{}, nil
			}})
			err := r.ensureRoutedSandboxFirewall(ctx)
			if !errors.Is(err, tc.want) || (deleted == 1) != tc.rollback || deleted > 1 {
				t.Fatalf("install error=%v, rollbacks=%d; want %v, rollback=%t", err, deleted, tc.want, tc.rollback)
			}
		})
	}
}

func TestEnvironmentGuardCreationAndRemovalRespectInspectionFailures(t *testing.T) {
	const ref = "haco-demo"
	table := routedSandboxGuardTable(ref)
	bridge := environmentBridgeName(ref)
	for _, tc := range []struct {
		name                          string
		remove                        bool
		want                          error
		deletedTables, deletedBridges int
	}{
		{"cannot-inspect", false, core.ErrRuntimeUnavailable, 0, 0},
		{"cannot-create", false, core.ErrRuntimeUnavailable, 0, 0},
		{"failed-rule", false, context.Canceled, 1, 0},
		{"cannot-inspect-for-removal", true, core.ErrRuntimeUnavailable, 0, 0},
		{"cannot-delete-guard", true, core.ErrRuntimeUnavailable, 1, 0},
		{"bridge-still-exists", true, core.ErrStorageBusy, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			deletedTables, deletedBridges := 0, 0
			r := New(&fakeRunner{run: func(runCtx context.Context, _ int, cmd string, args []string) (host.Result, error) {
				if cmd == "incus" {
					if !slices.Equal(args, []string{"network", "delete", bridge, "--project", sandboxBridgeResourceProject}) && !slices.Equal(args, []string{"network", "show", bridge, "--project", sandboxBridgeResourceProject}) {
						t.Fatal("unexpected bridge command", args)
					}
					if args[1] == "delete" {
						deletedBridges++
						return host.Result{}, core.ErrStorageBusy
					}
					return host.Result{Stdout: "managed: true"}, nil
				}
				if cmd != "sudo" || len(args) < 7 || !slices.Equal(args[:3], []string{"-n", "--", "nft"}) || args[5] != sandboxRoutedFirewallFamily || args[6] != table {
					t.Fatalf("unexpected guard command %s %v", cmd, args)
				}
				switch args[3] {
				case "list":
					if tc.name == "cannot-inspect" || tc.name == "cannot-inspect-for-removal" {
						return host.Result{}, core.ErrRuntimeUnavailable
					}
					if tc.name == "cannot-delete-guard" {
						return managedRoutedSourceGuardResult(table), nil
					}
					return host.Result{Stderr: "not found"}, core.ErrNotFound
				case "add":
					if args[4] == "table" && tc.name == "cannot-create" {
						return host.Result{}, core.ErrRuntimeUnavailable
					}
					if args[4] == "rule" && tc.name == "failed-rule" {
						cancel()
						return host.Result{}, runCtx.Err()
					}
				case "delete":
					if args[4] != "table" || runCtx.Err() != nil {
						t.Fatal("wrong guard rollback", args, runCtx.Err())
					}
					deletedTables++
					if tc.name == "cannot-delete-guard" {
						return host.Result{}, core.ErrRuntimeUnavailable
					}
				default:
					t.Fatal(args)
				}
				return host.Result{}, nil
			}})
			var err error
			if tc.remove {
				err = r.removeRoutedSandboxSourceGuard(ctx, ref)
			} else {
				err = r.ensureRoutedSandboxSourceGuard(ctx, ref, "10.240.0.0/24")
			}
			if !errors.Is(err, tc.want) || deletedTables != tc.deletedTables || deletedBridges != tc.deletedBridges {
				t.Fatalf("guard error=%v, table deletes=%d, bridge deletes=%d; want %v, %d, %d", err, deletedTables, deletedBridges, tc.want, tc.deletedTables, tc.deletedBridges)
			}
		})
	}
}

func TestRoutedProxyRequiresAnObservedLoopbackAddress(t *testing.T) {
	address := "1: lo inet " + sandboxRoutedProxyIPv4 + "/32 scope host lo"
	for _, tc := range []struct {
		name        string
		want        error
		adds, reads int
	}{
		{"other-interface", core.ErrIncompatibleState, 0, 0}, {"lost-add-reply", nil, 1, 2},
		{"failed-add", core.ErrRuntimeUnavailable, 1, 1}, {"missing-after-add", core.ErrIncompatibleState, 1, 1},
		{"cannot-confirm", core.ErrRuntimeUnavailable, 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			adds, reads := 0, 0
			r := New(&fakeRunner{run: func(_ context.Context, _ int, cmd string, args []string) (host.Result, error) {
				switch {
				case cmd == "ip" && slices.Equal(args, []string{"-o", "-4", "address", "show"}):
					if tc.name == "other-interface" {
						return host.Result{Stdout: strings.ReplaceAll(address, "lo", "eth0")}, nil
					}
				case cmd == "sudo" && slices.Equal(args, []string{"-n", "--", "ip", "address", "add", sandboxRoutedProxyIPv4 + "/32", "dev", "lo"}):
					adds++
					if tc.name == "lost-add-reply" || tc.name == "failed-add" {
						return host.Result{}, core.ErrRuntimeUnavailable
					}
				case cmd == "ip" && slices.Equal(args, []string{"-o", "-4", "address", "show", "dev", "lo"}):
					reads++
					if tc.name == "cannot-confirm" {
						return host.Result{}, core.ErrRuntimeUnavailable
					}
					if tc.name == "lost-add-reply" {
						return host.Result{Stdout: address}, nil
					}
				default:
					t.Fatalf("unexpected network change %s %v", cmd, args)
				}
				return host.Result{}, nil
			}})
			err := r.ensureRoutedProxyAddress(context.Background())
			if !errors.Is(err, tc.want) || adds != tc.adds || reads != tc.reads {
				t.Fatalf("address error=%v, adds=%d, verification reads=%d; want %v, %d, %d", err, adds, reads, tc.want, tc.adds, tc.reads)
			}
		})
	}
}
