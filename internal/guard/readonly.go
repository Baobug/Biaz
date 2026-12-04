package guard

import "strings"

// ReadOnlyCommand recognizes a single literal read/search invocation, not a
// general shell program. Substitution, redirection, compound commands and
// interpreter/preprocessor flags must continue through the normal guard.
func ReadOnlyCommand(command string) bool {
	return readOnlyCommand(command, 0)
}

func readOnlyCommand(command string, depth int) bool {
	args, ok := literalArgs(command)
	if !ok || len(args) == 0 {
		return false
	}
	if depth < 1 && len(args) == 3 && (args[1] == "-c" || args[1] == "-lc") {
		switch args[0] {
		case "sh", "bash", "zsh", "/bin/sh", "/bin/bash", "/bin/zsh":
			return readOnlyCommand(args[2], depth+1)
		}
	}
	switch strings.ToLower(args[0]) {
	case "get-content", "get-childitem", "get-location", "get-filehash", "get-item", "test-path", "select-string", "write-output":
	case "echo", "printf", "rg", "grep", "egrep", "fgrep", "cat", "head", "tail", "wc", "strings", "pwd", "ls":
	default:
		return false
	}
	for _, arg := range args[1:] {
		if strings.HasPrefix(arg, "--pre") || strings.HasPrefix(arg, "--hostname-bin") {
			return false
		}
	}
	return true
}

func literalArgs(command string) ([]string, bool) {
	var args []string
	var word strings.Builder
	var quote rune
	started, escaped := false, false
	flush := func() {
		if started {
			args = append(args, word.String())
			word.Reset()
			started = false
		}
	}
	for _, ch := range command {
		if escaped {
			if ch == '\n' || ch == '\r' {
				return nil, false
			}
			word.WriteRune(ch)
			escaped = false
			continue
		}
		if quote == '\'' {
			if ch == quote {
				quote = 0
			} else {
				word.WriteRune(ch)
			}
			continue
		}
		if ch == '$' || ch == '`' || ch == '\n' || ch == '\r' {
			return nil, false
		}
		if ch == '\\' {
			started, escaped = true, true
			continue
		}
		if quote == '"' {
			if ch == quote {
				quote = 0
			} else {
				word.WriteRune(ch)
			}
			continue
		}
		switch ch {
		case '\'', '"':
			started, quote = true, ch
		case ' ', '\t':
			flush()
		case ';', '&', '|', '<', '>', '(', ')', '{', '}', '#', '*', '?', '[', ']', '~':
			return nil, false
		default:
			started = true
			word.WriteRune(ch)
		}
	}
	if quote != 0 || escaped {
		return nil, false
	}
	flush()
	return args, true
}
