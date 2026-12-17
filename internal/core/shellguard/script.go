package shellguard

import (
	"regexp"
	"strings"
)

// Script is the static decomposition of a shell script into the programs it
// executes, for matching permission rules command by command instead of against
// the whole command line.
type Script struct {
	// Particles lists every executed program in source order, flattened across
	// "&&", "||", ";", "&", pipelines, newlines, subshells and groups, loop,
	// conditional and function bodies, and command or process substitutions
	// (including those inside here-documents and redirect targets). Each entry is
	// the normalized "executable arg..." text: quotes are removed, and an
	// argument with a dynamic part keeps its literal portion followed by "$" so a
	// pattern can never match text the script does not statically contain.
	// Plumbing that is not itself a program (cd, set, variable assignments,
	// loop keywords, redirects) is excluded.
	Particles []Particle
	// Plumbing lists the cd/set-style builtins that were skipped, so deny rules
	// can still see them.
	Plumbing []string
	// Nested lists commands recovered from "sudo"/"npx" arguments and from
	// "sh -c" / "pwsh -Command" strings. They are only evidence for deny rules:
	// a "sudo" grant does not have to name the wrapped program, and a "-c"
	// script is opaque.
	Nested []string
	// Whole is the trimmed script when it is exactly one simple command with
	// no substitutions, in which case the whole-line text is equivalent to the
	// command and may be matched too (keeping exact-line rules working).
	Whole string
	// Dangerous is set when the script combines commands in a way that no
	// per-command approval can make safe, such as piping a download into a
	// shell or interpreter (see [HasDangerousCombination]).
	Dangerous bool
	// Opaque is set when the script cannot be reduced to a static list of
	// programs: it does not parse, or it runs eval/source, a "-c" string, or a
	// command whose name is dynamic. Allow rules must not match an opaque
	// script; deny rules still match every command that was identified.
	Opaque bool
}

// Particle is one executed program of a [Script].
type Particle struct {
	// Text is the normalized "executable arg..." text rules match against.
	Text string
	// Grant names the pattern a standing grant for this program would use;
	// valid only when Grantable.
	Grant     GrantCommand
	Grantable bool
}

var (
	scriptOpaqueCommands = map[string]bool{
		"eval":   true,
		"source": true,
		".":      true,
	}

	scriptShells = map[string]bool{
		"bash": true,
		"sh":   true,
		"zsh":  true,
		"dash": true,
		"ksh":  true,
		"fish": true,
	}

	scriptWrappers = map[string]bool{
		"sudo": true,
		"npx":  true,
	}

	shellCommandFlag = regexp.MustCompile(`^-[A-Za-z]*c[A-Za-z]*$`)
)

// ParseScript decomposes a POSIX/Bash commandStr into the programs it executes.
// It walks the raw mvdan.cc/sh syntax tree, so every simple command is found
// wherever it hides, and builds each command's text with the same literal
// extraction the classifier uses. It never fails: input that cannot be
// understood is reported through [Script.Opaque].
func ParseScript(commandStr string) Script {
	return shDialect{}.ParseScript(commandStr)
}

// DenyTexts returns every command text a deny rule should be tried against:
// executed programs, skipped plumbing, and commands recovered from wrappers.
func (s Script) DenyTexts() []string {
	texts := make([]string, 0, len(s.Particles)+len(s.Plumbing)+len(s.Nested))
	texts = append(texts, s.Texts()...)
	texts = append(texts, s.Plumbing...)
	texts = append(texts, s.Nested...)

	return texts
}

// Texts returns the normalized text of every executed program.
func (s Script) Texts() []string {
	texts := make([]string, len(s.Particles))
	for i, particle := range s.Particles {
		texts[i] = particle.Text
	}

	return texts
}

// commandText renders a command as "executable arg ..." with literal arguments.
func commandText(pcmd ParsedCommand) string {
	parts := make([]string, 0, len(pcmd.Args)+1)
	parts = append(parts, pcmd.displayName())

	for i, arg := range pcmd.Args {
		if i < len(pcmd.ArgsIsDynamic) && pcmd.ArgsIsDynamic[i] {
			arg += "$"
		}

		parts = append(parts, arg)
	}

	return strings.TrimSpace(strings.Join(parts, " "))
}
