package shellguard

import (
	"path"
	"strings"

	pwshsyntax "github.com/masterkeysrd/pwsh/syntax"
)

func (d pwshDialect) ParseScript(commandStr string) Script {
	sb, err := d.parse(commandStr)
	if err != nil || sb == nil {
		return Script{Opaque: true}
	}

	b := &pwshScriptBuilder{
		dialect: d,
		src:     commandStr,
	}

	if len(sb.Using) > 0 || sb.ParamBlock != nil || sb.DynamicParam != nil || len(sb.Traps) > 0 {
		b.opaque = true
	}

	if pwshHasUnsafeDotNet(sb) {
		b.opaque = true
	}

	pwshsyntax.Walk(sb, b.visit)

	if b.calls == 0 && (b.hasNonEnvAssign || b.substitutions) {
		b.opaque = true
	}

	script := Script{
		Particles: b.particles,
		Plumbing:  b.plumbing,
		Nested:    b.nested,
		Dangerous: d.blockHasDangerousCombination(sb, 0),
		Opaque:    b.opaque,
	}

	hasNamedBlocks := len(sb.Using) > 0 ||
		sb.ParamBlock != nil ||
		sb.DynamicParam != nil ||
		sb.Begin != nil ||
		sb.Process != nil ||
		sb.EndBlock != nil ||
		sb.Clean != nil ||
		len(sb.Traps) > 0

	if !hasNamedBlocks &&
		len(sb.Stmts) == 1 &&
		b.calls == 1 &&
		!b.substitutions &&
		!b.opaque {
		if pl, ok := sb.Stmts[0].(*pwshsyntax.Pipeline); ok && !pl.Background && len(pl.Elements) == 1 {
			if _, simple := pl.Elements[0].(*pwshsyntax.Command); simple {
				script.Whole = strings.TrimSpace(commandStr)
			}
		}
	}

	return script
}

type pwshScriptBuilder struct {
	dialect         pwshDialect
	src             string
	particles       []Particle
	plumbing        []string
	nested          []string
	calls           int
	opaque          bool
	substitutions   bool
	hasNonEnvAssign bool
}

func (b *pwshScriptBuilder) visit(node pwshsyntax.Node) bool {
	switch n := node.(type) {
	case *pwshsyntax.SubExpr, *pwshsyntax.ArrayExpr:
		b.substitutions = true
	case *pwshsyntax.AssignmentStmt:
		envWrites := pwshEnvWrites(n.Left)
		if len(envWrites) == 0 {
			b.hasNonEnvAssign = true
		} else if pwshEnvWritesUnsafe(envWrites) {
			b.opaque = true
		}
	case *pwshsyntax.CommandExpr:
		if len(n.Redirections) > 0 {
			b.opaque = true
		}
	case *pwshsyntax.Command:
		b.command(n)
	}

	return true
}

func (b *pwshScriptBuilder) command(cmd *pwshsyntax.Command) {
	b.calls++

	if len(cmd.Elements) == 0 {
		return
	}

	pcmd := b.dialect.parseCommand(cmd, b.src, 0)

	if pcmd.execIsDynamic || pcmd.forceUnsafe || pcmd.opaque {
		b.opaque = true
	}

	if pcmd.Executable == "" {
		return
	}

	name := strings.ToLower(path.Base(strings.ReplaceAll(pcmd.Executable, `\`, "/")))
	text := pwshCommandScriptText(pcmd)

	switch {
	case grantPlumbing[name]:
		b.plumbing = append(b.plumbing, text)
	case scriptOpaqueCommands[name] || grantOpaque[name]:
		b.particles = append(b.particles, Particle{Text: text})
		b.opaque = true

		if name == "pwsh" || name == "powershell" {
			b.nestedPowerShell(cmd)
		} else if scriptShells[name] {
			b.nestedPosixShell(pcmd)
		}
	case scriptWrappers[name]:
		b.add(text, &pcmd)

		if len(pcmd.Args) > 0 {
			b.absorbNested(b.dialect.ParseScript(strings.Join(pcmd.Args, " ")))
		}
	default:
		if pcmd.opaque {
			b.particles = append(b.particles, Particle{Text: text})
			return
		}

		b.add(text, &pcmd)
	}
}

func (b *pwshScriptBuilder) add(text string, pcmd *ParsedCommand) {
	grant, ok := particleGrant(pcmd)
	b.particles = append(b.particles, Particle{
		Text:      text,
		Grant:     grant,
		Grantable: ok,
	})
}

func (b *pwshScriptBuilder) nestedPowerShell(cmd *pwshsyntax.Command) {
	if len(cmd.Elements) < 2 {
		return
	}

	argTokens := pwshElementsToTokens(cmd.Elements[1:], b.src)
	for i := range argTokens {
		tok := argTokens[i]
		if !tok.isParameter && !strings.HasPrefix(tok.value, "-") && !strings.HasPrefix(tok.value, "/") {
			continue
		}

		if isPwshCommandParam(tok.value) && i+1 < len(argTokens) && argTokens[i+1].isLiteral {
			b.absorbNested(b.dialect.ParseScript(argTokens[i+1].value))
			return
		}
	}
}

func (b *pwshScriptBuilder) nestedPosixShell(pcmd ParsedCommand) {
	for i, arg := range pcmd.Args {
		if !shellCommandFlag.MatchString(arg) {
			continue
		}

		if i+1 < len(pcmd.Args) {
			b.absorbNested(shDialect{}.ParseScript(pcmd.Args[i+1]))
		}

		return
	}
}

func (b *pwshScriptBuilder) absorbNested(inner Script) {
	b.nested = append(b.nested, inner.DenyTexts()...)

	if inner.Opaque {
		b.opaque = true
	}
}

func pwshCommandScriptText(pcmd ParsedCommand) string {
	parts := make([]string, 0, len(pcmd.Args)+1)
	parts = append(parts, pcmd.displayName())

	for i, arg := range pcmd.Args {
		if i < len(pcmd.ArgsIsDynamic) && pcmd.ArgsIsDynamic[i] {
			arg = "$"
		}

		parts = append(parts, arg)
	}

	return strings.TrimSpace(strings.Join(parts, " "))
}
