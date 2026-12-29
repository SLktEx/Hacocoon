package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SLktEx/Hacocoon/internal/controller/api"
	"github.com/SLktEx/Hacocoon/internal/controller/transport"
	"github.com/SLktEx/Hacocoon/internal/core"
)

func runEnvironment(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) > 0 && (args[0] == "tunnel" || args[0] == "exec") {
		return environmentCommand(ctx, args, os.Stdout, os.Stderr)
	}
	timeout := 15 * time.Minute
	if len(args) > 0 && args[0] == "import" {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return environmentCommand(ctx, args, os.Stdout, os.Stderr)
}

// An empty preference leaves the provider's built-in fallback intact. Never
// treat a failed preference read or an unavailable selected Image as absence.
func environmentCreateBase(ctx context.Context, client *controlapi.Client, explicit core.BaseName) (core.BaseName, error) {
	if explicit != "" {
		return explicit, nil
	}
	image, err := client.DefaultImage(ctx, "")
	if err != nil || image == "" {
		return "", err
	}
	_, err = client.InspectBase(ctx, image)
	return image, err
}

func environmentCommand(ctx context.Context, args []string, out, diagnostic io.Writer) int {
	if len(args) > 0 && args[0] == "exec" {
		return execCommand(ctx, controlapi.NewDefaultClient(), args[1:], os.Stdin, out, diagnostic)
	}
	if len(args) > 0 && args[0] == "ls" {
		args = append([]string{"list"}, args[1:]...)
	}
	if len(args) > 0 && args[0] == "inspect" {
		args = append([]string{"status"}, args[1:]...)
	}
	if requestedCommandHelp(append([]string{"env"}, args...), out) {
		return 0
	}
	usage := func() int {
		commandHelp(diagnostic, "env", cliLanguage())
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	if args[0] == "tunnel" {
		return forwardClientCommand(ctx, args[1:], out, diagnostic)
	}
	if args[0] == "import" {
		return importEnvironment(ctx, args[1:], out, diagnostic)
	}
	if args[0] == "export" {
		return exportEnvironment(ctx, args[1:], out, diagnostic)
	}
	if args[0] == "copy" {
		return copyEnvironment(ctx, args[1:], out, diagnostic)
	}
	if args[0] == "switch-base" {
		_, _ = fmt.Fprintln(diagnostic, cliMessage("env.switch_base_disabled"))
		return 2
	}
	if args[0] == "--help" || args[0] == "-h" {
		usage()
		return 0
	}
	flags := flag.NewFlagSet("haco env "+args[0], flag.ContinueOnError)
	configureCLIFlags(flags, diagnostic)
	var workspace, keyPath, base, resource, protocol, dnsMode string
	var targetPort int
	var port int
	var jsonOutput, noOCI, force bool
	switch args[0] {
	case "forward":
		flags.BoolVar(&jsonOutput, "json", false, cliMessage("flag.json"))
		flags.StringVar(&protocol, "protocol", "tcp", cliMessage("detail.protocol"))
		flags.IntVar(&port, "port", 0, cliMessage("detail.local_port"))
		flags.IntVar(&targetPort, "target-port", 0, cliMessage("detail.target_port"))
	case "create":
		flags.StringVar(&dnsMode, "dns", "host", cliMessage("flag.dns"))
		flags.BoolVar(&jsonOutput, "json", false, cliMessage("flag.json"))
		flags.BoolVar(&noOCI, "no-oci", false, cliMessage("flag.no_oci"))
		flags.StringVar(&workspace, "workspace", "", cliMessage("flag.workspace"))
		flags.StringVar(&base, "base", "", cliMessage("flag.base"))
		flags.StringVar(&resource, "resource", "", cliMessage("flag.resource"))
	case "ssh":
		flags.BoolVar(&jsonOutput, "json", false, cliMessage("flag.json"))
		flags.StringVar(&keyPath, "key", "", cliMessage("flag.ssh_key"))
	case "ssh-config":
	case "status", "list":
		flags.BoolVar(&jsonOutput, "json", false, cliMessage("flag.json"))
	case "delete":
		flags.BoolVar(&jsonOutput, "json", false, cliMessage("flag.json"))
		flags.BoolVar(&force, "f", false, "Stop before deleting")
		flags.BoolVar(&force, "force", false, "Stop before deleting")
	case "disconnect", "start", "stop":
		flags.BoolVar(&jsonOutput, "json", false, cliMessage("flag.json"))
	default:
		return usage()
	}
	flags.Usage = func() { usage() }
	if err := parseInterspersed(flags, args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	pos := flags.Args()
	n := 1
	if args[0] == "list" {
		n = 0
	}
	if args[0] == "disconnect" {
		n = 2
	}
	if len(pos) != n || (args[0] == "create" && (workspace == "" || !core.DNSMode(dnsMode).Valid())) || (args[0] == "ssh" && keyPath == "") {
		return usage()
	}
	client := controlapi.NewDefaultClient()
	mutating := args[0] == "create" || args[0] == "start" || args[0] == "stop" || args[0] == "delete" || args[0] == "ssh" || args[0] == "disconnect"
	if args[0] == "delete" {
		if _, err := fmt.Fprintf(diagnostic, cliLanguage().Text("daily.delete"), pos[0]); err != nil {
			return 1
		}
	}
	if mutating {
		fmt.Fprintf(diagnostic, "[running] environment_%s target=%q\n", args[0], pos[0])
	}
	var result any
	var err error
	switch args[0] {
	case "forward":
		result, err = client.ForwardEnvironment(ctx, pos[0], core.LocalPortRequest{Protocol: protocol, HostPort: port, TargetPort: targetPort})
	case "create":
		image, resolveErr := environmentCreateBase(ctx, client, core.BaseName(base))
		if resolveErr != nil {
			_, _ = fmt.Fprintf(diagnostic, "[failed] operation=environment_create stage=default_image reason=%s\n", dailyFailureReason(resolveErr))
			_, _ = fmt.Fprintln(diagnostic, cliMessage("env.default_image_failed"))
			return 1
		}
		result, err = client.CreateEnvironment(ctx, controlapi.EnvironmentCreateRequest{DNSMode: core.DNSMode(dnsMode), Name: pos[0], WorkspacePath: workspace, Base: image, PersistentResource: resource, SkipDefaultResource: noOCI})
		if err == nil && strings.HasPrefix(workspace, "managed:") {
			connectErr := client.ConnectGit(ctx, pos[0])
			if connectErr != nil && !isUnsupportedControllerError(connectErr) {
				err = connectErr
			}
		}
	case "delete":
		err = client.RemoveEnvironment(ctx, pos[0], force)
		result = "Environment deleted; explicit Volumes retained"
	case "list":
		var environments []core.Environment
		environments, err = client.ListEnvironments(ctx)
		if err == nil && !jsonOutput {
			if err := writeEnvironmentList(out, environments); err != nil {
				_, _ = fmt.Fprintln(diagnostic, cliMessage("error.write_result"))
				return 1
			}
			return 0
		}
		result = environments
	case "status":
		var status core.EnvironmentStatus
		status, err = client.EnvironmentStatus(ctx, pos[0])
		if err == nil && !jsonOutput {
			return writeEnvironmentStatus(out, status)
		}
		result = status
	case "ssh-config":
		var connections []core.ClientConnection
		connections, err = client.EnvironmentConnections(ctx, pos[0])
		if err == nil {
			err = writeSSHConfig(out, pos[0], connections)
			if err == nil {
				return 0
			}
		}
	case "start":
		err = client.StartEnvironment(ctx, pos[0])
		result = "Environment running; Workspace and persistent resources retained"
	case "stop":
		err = client.StopEnvironment(ctx, pos[0])
		result = "Environment stopped; Workspace retained"
	case "disconnect":
		err = client.UnforwardEnvironment(ctx, pos[0], pos[1])
		result = "Connection revoked"
	case "ssh":
		var key []byte
		key, err = os.ReadFile(keyPath)
		if err == nil {
			result, err = client.PrepareEnvironmentSSH(ctx, pos[0], core.SSHAccessRequest{PublicKey: string(key)})
		}
	}
	if err != nil {
		name := ""
		if len(pos) > 0 {
			name = pos[0]
		}
		return dailyFailure(diagnostic, "environment_"+args[0], "controller", name, err)
	}
	if args[0] == "delete" {
		cleanupDesktopSSH(ctx, client, pos[0], "", diagnostic)
	}
	if args[0] == "disconnect" {
		cleanupDesktopSSH(ctx, client, pos[0], pos[1], diagnostic)
	}
	if mutating {
		fmt.Fprintf(diagnostic, "[succeeded] environment_%s\n", args[0])
		if configEnvironmentName.MatchString(pos[0]) {
			switch args[0] {
			case "create", "start":
				_, _ = fmt.Fprintf(diagnostic, cliLanguage().Text("daily.next_open"), pos[0], pos[0])
			case "stop":
				_, _ = fmt.Fprintf(diagnostic, cliLanguage().Text("daily.resume"), pos[0], pos[0])
			case "delete":
				_, _ = fmt.Fprintln(diagnostic, cliLanguage().Text("daily.retained"))
			}
		}
	}
	if err := writeCLIResult(out, result, jsonOutput); err != nil {
		_, _ = fmt.Fprintln(diagnostic, cliMessage("error.write_result"))
		return 1
	}
	return 0
}

func isUnsupportedControllerError(err error) bool {
	var status *control.StatusError
	return errors.As(err, &status) && status.Code == "unsupported"
}
