package shellguard

var (
	// networkFetchers hold programs whose output is untrusted remote content.
	networkFetchers = map[string]bool{
		"curl":              true,
		"wget":              true,
		"invoke-webrequest": true,
		"iwr":               true,
		"invoke-restmethod": true,
		"irm":               true,
		"nc":                true,
		"ncat":              true,
		"netcat":            true,
		"socat":             true,
		"telnet":            true,
		"ssh":               true,
		"aria2c":            true,
		"http":              true,
		"https":             true,
		"fetch":             true,
		"ftp":               true,
		"lftp":              true,
		"tftp":              true,
		"lwp-get":           true,
	}

	// textExecutors hold programs that run the text they are given as code:
	// shells, language interpreters, and the builtins that evaluate strings.
	textExecutors = map[string]bool{
		"sh":                true,
		"bash":              true,
		"zsh":               true,
		"dash":              true,
		"ksh":               true,
		"ash":               true,
		"fish":              true,
		"csh":               true,
		"tcsh":              true,
		"python":            true,
		"python2":           true,
		"python3":           true,
		"pypy":              true,
		"pypy3":             true,
		"node":              true,
		"nodejs":            true,
		"deno":              true,
		"bun":               true,
		"ruby":              true,
		"perl":              true,
		"php":               true,
		"lua":               true,
		"luajit":            true,
		"tclsh":             true,
		"Rscript":           true,
		"rscript":           true,
		"osascript":         true,
		"pwsh":              true,
		"powershell":        true,
		"cmd":               true,
		"invoke-expression": true,
		"iex":               true,
		"invoke-command":    true,
		"icm":               true,
		"eval":              true,
		"source":            true,
		".":                 true,
		"xargs":             true,
	}

	// commandWrappers run the program named by one of their arguments.
	commandWrappers = map[string]bool{
		"sudo":        true,
		"doas":        true,
		"env":         true,
		"nohup":       true,
		"time":        true,
		"command":     true,
		"exec":        true,
		"nice":        true,
		"ionice":      true,
		"timeout":     true,
		"stdbuf":      true,
		"setsid":      true,
		"proxychains": true,
		"torify":      true,
	}
)

// HasDangerousCombination reports whether a POSIX/Bash commandStr feeds
// untrusted network output to something that executes it, a combination that
// stays unsafe even if every individual program is approved:
//
//   - a pipeline whose earlier stage runs a network fetcher (curl, wget, nc,
//     ssh, ...) and whose later stage runs a shell, language interpreter,
//     eval/source, xargs, or a dynamically named program
//     ("curl x | sh", "wget -qO- x | sudo bash", "curl x | tee f | python3");
//   - an executor handed a fetcher's output through a command or process
//     substitution or a redirect ("bash <(curl x)", "sh -c \"$(curl x)\"",
//     "eval \"$(wget -qO- x)\"", "source <(curl x)", "bash < <(curl x)").
//
// Unparsable input reports false; callers already treat that as unsafe.
func HasDangerousCombination(commandStr string) bool {
	return shDialect{}.HasDangerousCombination(commandStr)
}
