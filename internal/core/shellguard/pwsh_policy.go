package shellguard

import "github.com/masterkeysrd/tasksmith/api"

func registerPowerShellPolicyRules(p *Policy) {
	// Always-unsafe execution, host-state, and destructive cmdlets.
	for _, cmdlet := range []string{
		"invoke-expression",
		"invoke-command",
		"start-process",
		"start-job",
		"start-threadjob",
		"add-type",
		"set-executionpolicy",
		"new-object",
		"remove-variable",
		"clear-variable",
		"invoke-wmimethod",
		"get-wmiobject",
		"invoke-cimmethod",
		"register-scheduledtask",
		"new-service",
		"set-service",
		"stop-service",
		"start-service",
		"enter-pssession",
		"new-pssession",
		"enable-psremoting",
		"import-module",
		"import-clixml",
		"convertfrom-securestring",
		"set-authenticodesignature",
	} {
		p.Rules[cmdlet] = CommandRule{
			DefaultCategory: api.ActionExec,
			DefaultSafety:   api.SafetyUnsafe,
			TargetMode:      TargetsNone,
			CaseInsensitive: true,
		}
	}

	for _, cmdlet := range []string{
		"stop-computer",
		"restart-computer",
		"format-volume",
		"clear-disk",
		"stop-process",
	} {
		p.Rules[cmdlet] = CommandRule{
			DefaultCategory: api.ActionDelete,
			DefaultSafety:   api.SafetyUnsafe,
			TargetMode:      TargetsNone,
			CaseInsensitive: true,
		}
	}

	p.Rules["export-clixml"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		DefaultSafety:   api.SafetyUnsafe,
		TargetMode:      TargetsFirst,
		CaseInsensitive: true,
		PathFlags:       []string{"-Path", "-LiteralPath"},
	}

	// Read-only path cmdlets.
	readSwitchFlags := []string{
		"-Raw", "-Force", "-Recurse", "-Directory", "-File", "-Hidden",
		"-System", "-ReadOnly", "-Quiet", "-Leaf", "-Parent", "-Qualifier",
		"-IsAbsolute", "-Wait", "-Verbose", "-Debug",
	}

	readValueFlags := []string{
		"-TotalCount", "-Head", "-Tail", "-First", "-Last", "-Skip",
		"-Encoding", "-Delimiter", "-Filter", "-Include", "-Exclude",
		"-Depth", "-Stream", "-Algorithm", "-ErrorAction", "-WarningAction",
		"-OutVariable", "-PipelineVariable",
	}

	for _, cmdlet := range []string{
		"get-content",
		"get-childitem",
		"test-path",
		"resolve-path",
		"split-path",
		"join-path",
		"get-item",
		"get-itemproperty",
		"get-itempropertyvalue",
		"get-filehash",
	} {
		p.Rules[cmdlet] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsAll,
			CaseInsensitive: true,
			SwitchFlags:     readSwitchFlags,
			ValueFlags:      readValueFlags,
			PathFlags:       []string{"-Path", "-LiteralPath", "-ChildPath"},
		}
	}

	p.Rules["select-string"] = CommandRule{
		DefaultCategory: api.ActionRead,
		TargetMode:      TargetsSkipFirst,
		CaseInsensitive: true,
		SwitchFlags: []string{
			"-CaseSensitive", "-SimpleMatch", "-AllMatches", "-List",
			"-NotMatch", "-Quiet", "-Raw", "-Verbose", "-Debug",
		},
		ValueFlags: []string{
			"-Pattern", "-Encoding", "-Context", "-Include", "-Exclude",
			"-ErrorAction", "-WarningAction",
		},
		PathFlags: []string{"-Path", "-LiteralPath"},
	}

	p.Rules["compare-object"] = CommandRule{
		DefaultCategory: api.ActionRead,
		TargetMode:      TargetsPathLike,
		CaseInsensitive: true,
		SwitchFlags:     []string{"-IncludeEqual", "-ExcludeDifferent", "-PassThru", "-CaseSensitive"},
		ValueFlags:      []string{"-Property", "-SyncWindow", "-Culture"},
		PathFlags:       []string{"-Path", "-LiteralPath"},
	}

	// Read-only non-path cmdlets.
	for _, cmdlet := range []string{
		"get-location",
		"measure-object",
		"where-object",
		"select-object",
		"sort-object",
		"group-object",
		"format-table",
		"format-list",
		"format-wide",
		"out-string",
		"out-null",
		"write-output",
		"write-host",
		"get-date",
		"get-command",
		"get-help",
		"get-process",
		"convertfrom-json",
		"convertto-json",
		"foreach-object",
	} {
		p.Rules[cmdlet] = CommandRule{
			DefaultCategory: api.ActionRead,
			TargetMode:      TargetsNone,
			CaseInsensitive: true,
		}
	}

	// Write / mutate cmdlets.
	writeSwitchFlags := []string{"-Force", "-NoNewline", "-Append", "-PassThru", "-WhatIf", "-Confirm"}
	writeValueFlags := []string{
		"-Value", "-InputObject", "-Encoding", "-ItemType", "-Width",
		"-Stream", "-Property", "-ErrorAction", "-WarningAction",
	}

	for _, cmdlet := range []string{
		"set-content",
		"add-content",
		"out-file",
		"set-item",
		"set-itemproperty",
		"new-itemproperty",
	} {
		p.Rules[cmdlet] = CommandRule{
			DefaultCategory: api.ActionWrite,
			TargetMode:      TargetsFirst,
			CaseInsensitive: true,
			SwitchFlags:     writeSwitchFlags,
			ValueFlags:      writeValueFlags,
			PathFlags:       []string{"-Path", "-LiteralPath", "-FilePath"},
		}
	}

	p.Rules["new-item"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsAll,
		CaseInsensitive: true,
		SwitchFlags:     writeSwitchFlags,
		ValueFlags:      writeValueFlags,
		PathFlags:       []string{"-Path", "-LiteralPath", "-Name"},
	}

	p.Rules["copy-item"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsReadSourcesWriteDest,
		CaseInsensitive: true,
		SwitchFlags:     []string{"-Force", "-Recurse", "-PassThru", "-Container", "-WhatIf", "-Confirm"},
		ValueFlags:      []string{"-Filter", "-Include", "-Exclude", "-ErrorAction"},
		PathFlags:       []string{"-Path", "-LiteralPath", "-Destination"},
	}

	p.Rules["move-item"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsAll,
		CaseInsensitive: true,
		SwitchFlags:     []string{"-Force", "-PassThru", "-WhatIf", "-Confirm"},
		ValueFlags:      []string{"-Filter", "-Include", "-Exclude", "-ErrorAction"},
		PathFlags:       []string{"-Path", "-LiteralPath", "-Destination"},
	}

	p.Rules["rename-item"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsAll,
		CaseInsensitive: true,
		SwitchFlags:     []string{"-Force", "-PassThru", "-WhatIf", "-Confirm"},
		ValueFlags:      []string{"-ErrorAction"},
		PathFlags:       []string{"-Path", "-LiteralPath", "-NewName"},
	}

	p.Rules["clear-content"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsAll,
		CaseInsensitive: true,
		SwitchFlags:     []string{"-Force", "-WhatIf", "-Confirm"},
		ValueFlags:      []string{"-Filter", "-Include", "-Exclude", "-Stream"},
		PathFlags:       []string{"-Path", "-LiteralPath"},
	}

	p.Rules["tee-object"] = CommandRule{
		DefaultCategory: api.ActionWrite,
		TargetMode:      TargetsFirst,
		CaseInsensitive: true,
		SwitchFlags:     []string{"-Append"},
		ValueFlags:      []string{"-Variable", "-InputObject"},
		PathFlags:       []string{"-FilePath", "-LiteralPath"},
	}

	// Delete cmdlets.
	for _, cmdlet := range []string{"remove-item", "remove-itemproperty"} {
		p.Rules[cmdlet] = CommandRule{
			DefaultCategory: api.ActionDelete,
			TargetMode:      TargetsAll,
			CaseInsensitive: true,
			SwitchFlags:     []string{"-Force", "-Recurse", "-WhatIf", "-Confirm"},
			ValueFlags:      []string{"-Filter", "-Include", "-Exclude", "-Stream", "-Name"},
			PathFlags:       []string{"-Path", "-LiteralPath"},
		}
	}

	// Network cmdlets.
	for _, cmdlet := range []string{"invoke-webrequest", "invoke-restmethod", "test-netconnection"} {
		p.Rules[cmdlet] = CommandRule{
			DefaultCategory: api.ActionNet,
			TargetMode:      TargetsNone,
			CaseInsensitive: true,
			SwitchFlags:     []string{"-UseBasicParsing", "-SkipCertificateCheck"},
			ValueFlags:      []string{"-Method", "-Headers", "-Body", "-ContentType", "-TimeoutSec", "-UserAgent"},
			PathFlags:       []string{"-OutFile"},
		}
	}

	// Nested shells.
	for _, sh := range []string{"pwsh", "powershell", "cmd"} {
		p.Rules[sh] = CommandRule{
			DefaultCategory: api.ActionExec,
			TargetMode:      TargetsNone,
			CaseInsensitive: true,
			PathFlags:       []string{"-File"},
		}
	}
}
