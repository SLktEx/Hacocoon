package cli

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/cli/ui"
)

func TestCLIMessageSelection(t *testing.T) {
	for _, tc := range []struct{ all, messages, lang, want string }{
		{"", "", "ja_JP.UTF-8", "使い方:"},
		{"C", "ja", "ja", "Usage:"},
		{"", "ja", "en_US.UTF-8", "使い方:"},
		{"fr_FR.UTF-8", "ja", "ja", "Usage:"},
		{"", "", "", "Usage:"},
	} {
		t.Run(tc.all+"/"+tc.messages+"/"+tc.lang, func(t *testing.T) {
			t.Setenv("LC_ALL", tc.all)
			t.Setenv("LC_MESSAGES", tc.messages)
			t.Setenv("LANG", tc.lang)
			if got := cliMessage("help.usage"); got != tc.want {
				t.Fatalf("got %q", got)
			}
		})
	}
}

func TestLocalizedHelpKeepsCommands(t *testing.T) {
	var en, ja bytes.Buffer
	writeLocalizedHelp(&en, cliui.English)
	writeLocalizedHelp(&ja, cliui.Japanese)
	if !strings.Contains(ja.String(), "開発環境を作る") || !strings.Contains(ja.String(), "設定や接続の問題") {
		t.Fatal(ja.String())
	}
	commands := func(text string) string {
		var names []string
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && len(line) >= 13 {
				names = append(names, line[:13])
			}
		}
		return strings.Join(names, "\n")
	}
	if commands(en.String()) != commands(ja.String()) {
		t.Fatal("language changed commands; wrapped explanations may occupy different line counts")
	}
	for _, output := range []string{en.String(), ja.String()} {
		if strings.Contains(output, "\x1b") || strings.Contains(output, "help.") || strings.Contains(output, "%!") {
			t.Fatal(output)
		}
	}
}

func TestSecurityUIOptIn(t *testing.T) {
	for _, language := range []cliui.Language{cliui.English, cliui.Japanese} {
		for _, mode := range []string{"", "0", "1"} {
			t.Setenv("HACO_SECURITY_UI", mode)
			var out bytes.Buffer
			writeLocalizedHelp(&out, language)
			for _, name := range []string{"approve", "config", "network", "git"} {
				if strings.Contains(out.String(), "\n  "+name+" ") != (mode == "1") {
					t.Fatalf("unexpected visibility for %s in mode %q", name, mode)
				}
			}
			if !strings.Contains(out.String(), "haco open") {
				t.Fatal("development entry missing")
			}
		}
	}
}

func TestCLIFlagHelpHeading(t *testing.T) {
	for _, locale := range []string{"C", "ja_JP.UTF-8"} {
		t.Run(locale, func(t *testing.T) {
			t.Setenv("LC_ALL", locale)
			var output bytes.Buffer
			flags := flag.NewFlagSet("haco approve", flag.ContinueOnError)
			configureCLIFlags(flags, &output)
			flags.Bool("json", false, cliMessage("approval.flag_json"))
			if err := flags.Parse([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
				t.Fatal(err)
			}
			want := "Usage of haco approve:"
			if locale != "C" {
				want = "haco approve の使い方:"
			}
			if !strings.Contains(output.String(), want) || !strings.Contains(output.String(), "-json") {
				t.Fatal(output.String())
			}
		})
	}
}
