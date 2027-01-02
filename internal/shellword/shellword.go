// Package shellword quotes words in the commands that botpoker and the SDK's
// tools print for a coach to paste.
package shellword

import (
	"runtime"
	"strings"
)

// Quote is s as one word for the shell a coach of this system most likely has:
// PowerShell on Windows, a POSIX shell elsewhere. It is s itself if s holds
// nothing that such a shell treats specially.
func Quote(s string) string {
	if runtime.GOOS == "windows" {
		return powershell(s)
	}
	return posix(s)
}

// In is the line that runs command in the folder dir, and only there, in the
// shell that Quote is for. The shell is in dir after it.
func In(dir, command string) string {
	if runtime.GOOS == "windows" {
		return inPowerShell(dir, command)
	}
	return inPOSIX(dir, command)
}

func inPOSIX(dir, command string) string { return "cd " + posix(dir) + " && " + command }

// inPowerShell doesn't use cd, which takes the [1] in a folder's name for a
// pattern and may go to another folder. Windows PowerShell has no &&.
func inPowerShell(dir, command string) string {
	return "Set-Location -LiteralPath " + powershell(dir) + " -ErrorAction Stop; " + command
}

const plain = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+:./_-"

func posix(s string) string {
	if s != "" && strings.Trim(s, plain+"@%=,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// powershell quotes with double quotes where it can, which cmd.exe and Git Bash
// read too. A backslash is quoted for Git Bash alone. PowerShell takes
// typographic quotes for plain ones, and splits a word that starts with a dash
// at its first dot or colon.
func powershell(s string) string {
	if s != "" && s[0] != '-' && strings.Trim(s, plain) == "" {
		return s
	}
	// A program takes a backslash and the quote after it for a quote. A path
	// may end in a slash as well.
	if p := strings.TrimRight(s, `\`); p != s {
		s = p + "/"
	}
	if !strings.ContainsAny(s, "$`\"“”„") {
		return `"` + s + `"`
	}
	return "'" + strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(s) + "'"
}
