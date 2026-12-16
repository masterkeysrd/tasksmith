package shellguard

import (
	"path"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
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
	// "sh -c" strings. They are only evidence for deny rules: a "sudo" grant
	// does not have to name the wrapped program, and a "-c" script is opaque.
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

// ParseScript decomposes commandStr into the programs it executes. It walks the
// raw mvdan.cc/sh syntax tree, so every simple command is found wherever it
// hides, and builds each command's text with the same literal extraction the
// classifier uses. It never fails: input that cannot be understood is reported
// through [Script.Opaque].
func ParseScript(commandStr string) Script {
	parsed, err := syntax.NewParser().Parse(strings.NewReader(commandStr), "")
	if err != nil || parsed == nil {
		return Script{Opaque: true}
	}

	b := &scriptBuilder{}
	for _, stmt := range parsed.Stmts {
		syntax.Walk(stmt, b.visit)
	}

	script := Script{
		Particles: b.particles,
		Plumbing:  b.plumbing,
		Nested:    b.nested,
		Dangerous: fileHasDangerousCombination(parsed),
		Opaque:    b.opaque,
	}

	if len(parsed.Stmts) == 1 && b.calls == 1 && !b.substitutions && !b.opaque {
		if _, simple := parsed.Stmts[0].Cmd.(*syntax.CallExpr); simple {
			script.Whole = strings.TrimSpace(commandStr)
		}
	}

	return script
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

type scriptBuilder struct {
	particles     []Particle
	plumbing      []string
	nested        []string
	calls         int
	opaque        bool
	substitutions bool
}

func (b *scriptBuilder) visit(node syntax.Node) bool {
	switch n := node.(type) {
	case *syntax.DblQuoted:
		for _, part := range n.Parts {
			// The $(cat <<'EOF' ... EOF) idiom is a literal string, not a
			// program: the classifier folds it the same way.
			if cs, ok := part.(*syntax.CmdSubst); ok {
				if _, static := staticCatHeredocLiteral(cs); static {
					continue
				}
			}

			syntax.Walk(part, b.visit)
		}

		return false
	case *syntax.CmdSubst, *syntax.ProcSubst:
		b.substitutions = true
	case *syntax.CallExpr:
		b.call(n)
	}

	return true
}

func (b *scriptBuilder) call(node *syntax.CallExpr) {
	b.calls++

	if len(node.Args) == 0 {
		return
	}

	// "$X args", "$(which go) args", and "go$X args" run a program that is only
	// known at run time.
	if hasVariableOrCmdSubst(node.Args[0]) {
		b.opaque = true
		return
	}

	pcmd, _, err := parseCallExpr(node)
	if err != nil {
		b.opaque = true
		return
	}

	text := commandText(pcmd)
	name := path.Base(pcmd.Executable)

	switch {
	case grantPlumbing[name]:
		b.plumbing = append(b.plumbing, text)
	case scriptOpaqueCommands[name]:
		b.add(text, &pcmd)
		b.opaque = true
	case scriptShells[name]:
		b.add(text, &pcmd)
		b.shell(pcmd)
	case scriptWrappers[name]:
		b.add(text, &pcmd)
		b.wrapped(pcmd)
	default:
		b.add(text, &pcmd)
	}
}

func (b *scriptBuilder) add(text string, pcmd *ParsedCommand) {
	grant, ok := particleGrant(pcmd)
	b.particles = append(b.particles, Particle{Text: text, Grant: grant, Grantable: ok})
}

// shell handles "sh -c <script>": the string runs later, so the script is
// opaque, but whatever commands it names remain evidence for deny rules.
func (b *scriptBuilder) shell(pcmd ParsedCommand) {
	for i, arg := range pcmd.Args {
		if !shellCommandFlag.MatchString(arg) {
			continue
		}

		b.opaque = true

		if i+1 < len(pcmd.Args) {
			b.absorbNested(ParseScript(pcmd.Args[i+1]))
		}

		return
	}
}

// wrapped records the program a sudo/npx invocation runs for deny matching.
func (b *scriptBuilder) wrapped(pcmd ParsedCommand) {
	if len(pcmd.Args) == 0 {
		return
	}

	b.absorbNested(ParseScript(strings.Join(pcmd.Args, " ")))
}

func (b *scriptBuilder) absorbNested(inner Script) {
	b.nested = append(b.nested, inner.DenyTexts()...)

	if inner.Opaque {
		b.opaque = true
	}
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

func scriptFromChain(chain CommandChain, raw string) Script {
	b := &chainScriptBuilder{opaque: chain.Opaque}

	for _, p := range chain.Pipelines {
		for _, cmd := range p.Commands {
			b.visit(cmd)
		}
	}

	dangerous := chainHasDangerousCombination(chain)

	script := Script{
		Particles: b.particles,
		Plumbing:  b.plumbing,
		Nested:    b.nested,
		Dangerous: dangerous,
		Opaque:    b.opaque,
	}

	if len(chain.Pipelines) == 1 &&
		len(chain.Pipelines[0].Commands) == 1 &&
		b.calls == 1 &&
		!b.substitutions &&
		!b.opaque &&
		!chain.IsCompound {
		script.Whole = strings.TrimSpace(raw)
	}

	return script
}

type chainScriptBuilder struct {
	particles     []Particle
	plumbing      []string
	nested        []string
	calls         int
	opaque        bool
	substitutions bool
}

func (b *chainScriptBuilder) visit(cmd ParsedCommand) {
	if cmd.group != nil {
		for _, p := range cmd.group.Pipelines {
			for _, sub := range p.Commands {
				b.visit(sub)
			}
		}

		return
	}

	if cmd.Subshell != nil {
		for _, p := range cmd.Subshell.Pipelines {
			for _, sub := range p.Commands {
				b.visit(sub)
			}
		}

		return
	}

	if cmd.HasCmdSubst || len(cmd.SubstCommands) > 0 {
		b.substitutions = true
		for _, sub := range cmd.SubstCommands {
			b.visit(sub)
		}
	}

	if cmd.Executable == "" {
		if len(cmd.Redirects) > 0 || cmd.execIsDynamic || cmd.forceUnsafe || cmd.opaque {
			b.opaque = true
		}

		return
	}

	b.calls++

	if cmd.execIsDynamic || cmd.forceUnsafe || cmd.opaque {
		b.opaque = true
	}

	name := strings.ToLower(path.Base(strings.ReplaceAll(cmd.Executable, `\`, "/")))
	text := commandText(cmd)

	switch {
	case grantPlumbing[name]:
		b.plumbing = append(b.plumbing, text)
	case scriptOpaqueCommands[name] || grantOpaque[name]:
		b.particles = append(b.particles, Particle{Text: text})
		b.opaque = true

		if cmd.SubChain != nil {
			nested := scriptFromChain(*cmd.SubChain, "")
			b.nested = append(b.nested, nested.DenyTexts()...)
		} else if cmd.SubCommand != nil {
			b.nested = append(b.nested, commandText(*cmd.SubCommand))
		}
	default:
		if cmd.opaque {
			b.particles = append(b.particles, Particle{Text: text})
			return
		}

		grant, ok := particleGrant(&cmd)
		b.particles = append(b.particles, Particle{
			Text:      text,
			Grant:     grant,
			Grantable: ok,
		})
	}
}
