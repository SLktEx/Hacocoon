"""Ordinary exec argv and completion checks for the existing disposable fixture."""


def verify_arguments(name, invoke):
    arguments = ("", "two words", "日本語", "-i", "--", "")
    expected_output = "\x00two words\x00日本語\x00-i\x00--\x00\x00"
    for status in (0, 7):
        output = invoke(
            "exec", name, "--", "sh", "-c",
            r'printf "%s\000" "$@"; exit "$0"', str(status), *arguments,
            expected=status,
        )
        if output != expected_output:
            raise RuntimeError("ordinary exec argument boundaries changed")
