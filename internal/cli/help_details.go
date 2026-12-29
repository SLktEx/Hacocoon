package cli

import (
	"github.com/SLktEx/Hacocoon/internal/cli/ui"
	"github.com/SLktEx/Hacocoon/internal/client/forward"
	"strings"
)

// Presentation metadata is attached once. Parsing, default values, lifecycle and
// approval decisions remain in their existing command/service owners.
func init() {
	const repoDetail = "detail.repo"
	field := func(syntax, message string) cliui.HelpField { return cliui.HelpField{Syntax: syntax, Message: message} }
	json := field("--json", "flag.json")
	yes := field("--yes", "detail.yes")
	base := field("--base <base>", "detail.base")
	noOCI := field("--no-oci", "flag.no_oci")
	env := field("<name>", "detail.env")
	snapshot := field("<snapshot-id>", "detail.snapshot")
	connection := field("<connection-id>", "detail.connection")
	path := field("--path <directory>", "detail.path")
	name := field("--name <name>", "detail.work_name")
	repos := field("--repo <id[,id...]>", "detail.repos")
	oci := field("--oci auto|none|oci:<store>", "detail.oci")
	protocol := field("--protocol tcp|udp", "detail.protocol")
	port := field("--port <port>", "detail.target_port")
	kind := field("--kind external|host|environment", "detail.kind")
	target := field("--target <name>", "detail.target")
	duration := field("--duration <duration>", "detail.duration")
	store := field("<store>", "detail.store")
	baseName := field("<base>", "detail.base_name")
	set := func(paths []string, arguments, options []cliui.HelpField, notes ...string) {
		for i := range helpPages {
			for _, path := range paths {
				if helpPages[i].Path == path {
					helpPages[i].Arguments = arguments
					helpPages[i].Options = options
					helpPages[i].Notes = notes
				}
			}
		}
	}
	set([]string{"exec", "env exec"}, []cliui.HelpField{env}, []cliui.HelpField{field("-i", "detail.exec_input"), field("-t", "detail.exec_tty"), field("-w DIRECTORY", "detail.exec_workdir")})
	set([]string{"create"}, []cliui.HelpField{baseName}, []cliui.HelpField{name, field("--volume VOLUME", "detail.volume"), json})
	set([]string{"volume create"}, []cliui.HelpField{name}, []cliui.HelpField{field("--container ENV", "detail.env"), json})
	set([]string{"image rm"}, []cliui.HelpField{baseName}, []cliui.HelpField{yes})
	set([]string{"rm"}, []cliui.HelpField{env}, []cliui.HelpField{field("-f", "detail.force_delete")})
	set([]string{"open"}, []cliui.HelpField{field("[ENV or IMAGE]", "detail.env")}, []cliui.HelpField{field("--new", "detail.new"), field("--select", "open.select"), name, field("--volume VOLUME", "detail.volume"), field("--snapshot SNAPSHOT", "detail.snapshot"), field("--client vscode|ssh|none", "detail.client"), json, field("--port PORT", "detail.preview_port"), field("--close", "detail.close_preview"), field("--no-browser", "detail.no_browser")})
	set([]string{"env list", "repo list", "workspace list", "plugin oci store list"}, nil, []cliui.HelpField{json})
	set([]string{"cache settings"}, nil, []cliui.HelpField{json})
	set([]string{"cache configure"}, []cliui.HelpField{field("<file>", "cache.file")}, []cliui.HelpField{json}, "cache.configured")
	set([]string{"cache status"}, []cliui.HelpField{env}, []cliui.HelpField{json})
	set([]string{"cache recover"}, []cliui.HelpField{field("[env]", "detail.env"), field("[area]", "cache.recover")}, []cliui.HelpField{json, field("--all", "cache.all")}, "cache.recovered")
	set([]string{"cache history"}, []cliui.HelpField{field("[env]", "detail.env"), field("[area]", "cache.history")}, []cliui.HelpField{json, field("--all", "cache.all")}, "cache.history")
	set([]string{"cache clear"}, []cliui.HelpField{field("[env]", "detail.env"), field("[area]", "cache.clear")}, []cliui.HelpField{json, field("--all", "cache.all"), field("--yes", "cache.clear_yes")}, "cache.clear_warning")
	set([]string{"cache empty"}, []cliui.HelpField{field("[env]", "detail.env"), field("[area]", "cache.empty")}, []cliui.HelpField{json, field("--preview", "cache.empty_preview"), field("--all", "cache.empty_all"), field("--yes", "cache.empty_yes")}, "cache.empty_warning")
	set([]string{"cache collect"}, []cliui.HelpField{field("<env>", "detail.stopped"), field("[area]", "cache.area_option")}, []cliui.HelpField{json}, "cache.next")
	set([]string{"version"}, nil, []cliui.HelpField{json})
	set([]string{"git status", "git reconcile"}, []cliui.HelpField{env}, []cliui.HelpField{json, field("--request <request-id>", "git.recovery.request")}, "git.recovery.next")
	set([]string{"doctor"}, []cliui.HelpField{field("[environment]", "detail.doctor_env")}, []cliui.HelpField{json, field("--fix", "env.doctor.fix")})
	set([]string{"setup"}, []cliui.HelpField{field("[environment]", "detail.setup_env")}, []cliui.HelpField{field("--script <path>", "detail.setup_script"), field("--clear-script", "detail.setup_clear"), field("--reapply-script", "detail.setup_reapply"), field("--script-result", "detail.setup_result")})
	set([]string{"config"}, nil, []cliui.HelpField{field("--edit", "detail.config_edit"), field("--file <file>", "detail.config_file")})
	set([]string{"approve"}, []cliui.HelpField{field("[request-id]", "detail.approve_request")}, []cliui.HelpField{field("--list", "approval.flag_list"), field("--json", "approval.flag_json")})
	set([]string{"reclaim"}, nil, []cliui.HelpField{field("--yes", "detail.reclaim_yes"), field("--status", "detail.reclaim_status"), field("--review", "detail.reclaim_review")}, "detail.reclaim_before")
	set([]string{"env create"}, []cliui.HelpField{field("<name>", "detail.env_new")}, []cliui.HelpField{field("--workspace <workspace>", "detail.workspace_required"), base, field("--resource oci:<store>", "flag.resource"), field("--dns <mode>", "flag.dns"), noOCI}, "detail.retention")
	set([]string{"env status"}, []cliui.HelpField{env}, []cliui.HelpField{json})
	set([]string{"env start", "env stop", "env ssh-config", "git connect"}, []cliui.HelpField{env}, nil, "detail.retention")
	set([]string{"env delete"}, []cliui.HelpField{env}, []cliui.HelpField{field("-f", "detail.force_delete"), json})
	set([]string{"env ssh"}, []cliui.HelpField{env}, []cliui.HelpField{field("--key <public-key-file>", "flag.ssh_key")})
	set([]string{"env disconnect"}, []cliui.HelpField{env, connection}, nil)
	set([]string{"env forward"}, []cliui.HelpField{env}, []cliui.HelpField{field("--target-port <port>", "detail.target_port"), protocol, field("--port <local-port>", "detail.local_port")})
	set([]string{"env tunnel"}, []cliui.HelpField{env}, clientforward.HelpOptions())
	set([]string{"env copy"}, []cliui.HelpField{field("<stopped-env>", "detail.stopped"), field("[new-env]", "detail.copy_name")}, []cliui.HelpField{json})
	set([]string{"env export"}, []cliui.HelpField{field("<stopped-env>", "detail.stopped"), field("[file.haco]", "detail.archive_out")}, []cliui.HelpField{json})
	set([]string{"env import"}, []cliui.HelpField{field("<file.haco>", "detail.archive_in"), field("[new-env]", "detail.import_name")}, []cliui.HelpField{json})
	set([]string{"repo add"}, []cliui.HelpField{field("[<id>]", repoDetail), field("<URL>", "detail.remote")}, []cliui.HelpField{field("--directory <name>", "detail.directory")}, "detail.read_access")
	set([]string{"repo inspect"}, []cliui.HelpField{field("<name>", repoDetail)}, []cliui.HelpField{json})
	set([]string{"repo delete"}, []cliui.HelpField{field("<name>", repoDetail)}, []cliui.HelpField{yes})
	set([]string{"workspace create"}, []cliui.HelpField{field("<workspace>", "detail.workspace_new")}, []cliui.HelpField{repos, field("--branch <branch>", "detail.branch")})
	set([]string{"workspace prepare"}, nil, []cliui.HelpField{path, repos, name, base, oci})
	set([]string{"workspace import"}, []cliui.HelpField{field("<checkout>", "detail.worktree_input")}, []cliui.HelpField{path, name, field("--repo <name>", repoDetail), base, oci})
	set([]string{"workspace fork"}, []cliui.HelpField{field("<source>", "detail.workspace_source")}, []cliui.HelpField{path, name, field("--repo <first,second>", "detail.fork_repos"), field("--base <base>", "detail.fork_base")})
	set([]string{"workspace delete"}, []cliui.HelpField{field("<workspace>", "detail.workspace")}, []cliui.HelpField{yes})
	set([]string{"git approve", "git deny"}, []cliui.HelpField{field("<id>", "detail.request")}, []cliui.HelpField{field("--save env|all|ask-env|ask-all", "detail.saved")}, "detail.read_access")
	set([]string{"base list", "image list", "image ls"}, nil, []cliui.HelpField{field("--all", "detail.base_all"), json})
	set([]string{"base inspect", "image inspect"}, []cliui.HelpField{baseName}, nil)
	set([]string{"base import", "image import"}, []cliui.HelpField{field("<image.tar>", "base.import.archive")}, []cliui.HelpField{field("--name <base>", "base.packer_name"), field("--max-image-size <size>", "base.max_image_size"), json})
	set([]string{"base build", "image build"}, []cliui.HelpField{field("<directory | definition.json>", "base.packer_context")}, []cliui.HelpField{field("--name <base>", "base.packer_name"), field("--max-image-size <size>", "base.max_image_size"), field("--from <base>", "base.packer_from"), field("--builder <env>", "base.builder_name"), field("--output", "base.packer_output"), json})
	set([]string{"base delete", "image delete"}, []cliui.HelpField{field("<name-or-fingerprint>", "detail.base_delete")}, []cliui.HelpField{yes})
	set([]string{"snapshot create"}, []cliui.HelpField{env}, []cliui.HelpField{name, json})
	set([]string{"snapshot inspect"}, []cliui.HelpField{snapshot}, []cliui.HelpField{json, field("--details", "snapshot.inspect.details")})
	set([]string{"snapshot list"}, []cliui.HelpField{field("[env]", "detail.snapshot_env")}, []cliui.HelpField{json})
	set([]string{"snapshot delete"}, []cliui.HelpField{snapshot}, nil)
	set([]string{"plugin oci store inspect"}, []cliui.HelpField{store}, nil)
	set([]string{"plugin oci store create"}, []cliui.HelpField{field("<store>", "detail.store_new")}, []cliui.HelpField{field("--from <store>", "detail.store_from")})
	set([]string{"plugin oci store delete"}, []cliui.HelpField{store}, []cliui.HelpField{yes})
	imageTarget := field("[<env-or-store-id>]", "detail.image_target")
	runtime := field("--runtime nerdctl|docker", "detail.runtime")
	hostImages := field("--host", "detail.host_images")
	set([]string{"plugin oci image list"}, []cliui.HelpField{imageTarget}, []cliui.HelpField{field("--unused", "detail.unused_list"), runtime, json, hostImages})
	set([]string{"plugin oci image delete"}, []cliui.HelpField{imageTarget, field("[<image-id-or-tag>]", "detail.image")}, []cliui.HelpField{field("--unused", "detail.unused_delete"), runtime, yes, hostImages})
	set([]string{"network tcp", "network udp"}, nil, []cliui.HelpField{target, field("--port <port>", "detail.network_port"), kind, field("--listen <address>", "detail.listen"), duration})
	set([]string{"network revoke"}, []cliui.HelpField{connection}, nil)
	set([]string{"network host add"}, []cliui.HelpField{field("<name>", "detail.service_new")}, []cliui.HelpField{field("--address <IP>", "detail.host_address"), port, protocol})
	set([]string{"network host remove"}, []cliui.HelpField{field("<name>", "detail.service")}, nil)
	set([]string{"network rule"}, nil, []cliui.HelpField{field("--env <name>", "detail.rule_env"), target, field("--port <port>", "detail.network_port"), field("--decision allow|ask|deny", "detail.decision"), kind, protocol, duration, field("--ttl <duration>", "detail.ttl"), field("--scope instance|environment|global", "detail.scope")})
	aws := []cliui.HelpField{field("--env <name>", "detail.aws_env"), field("--profile <name>", "detail.aws_profile"), field("--region <region>", "detail.aws_region")}
	set([]string{"aws s3 ls"}, []cliui.HelpField{field("<s3://bucket/prefix>", "detail.s3_prefix")}, aws)
	set([]string{"aws s3 cp"}, []cliui.HelpField{field("<s3://bucket/key>", "detail.s3_object"), field("<file>", "detail.download")}, aws)
	set([]string{"ssh setup"}, []cliui.HelpField{field("[environment]", "detail.env_optional")}, nil)
	for i := range helpPages {
		page := &helpPages[i]
		if !strings.Contains(page.Syntax, "--json") {
			continue
		}
		found := false
		for _, option := range page.Options {
			if option.Syntax == "--json" {
				found = true
			}
		}
		if !found {
			page.Options = append(page.Options, json)
		}
	}

}
