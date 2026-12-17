package shellguard

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

func (d shDialect) ParseScript(commandStr string) Script {
	parsed, err := d.parse(commandStr)
	if err != nil || parsed == nil {
		return Script{Opaque: true}
	}

	b := &shScriptBuilder{dialect: d}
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

type shScriptBuilder struct {
	dialect       shDialect
	particles     []Particle
	plumbing      []string
	nested        []string
	calls         int
	opaque        bool
	substitutions bool
}

func (b *shScriptBuilder) visit(node syntax.Node) bool {
	switch n := node.(type) {
	case *syntax.DblQuoted:
		for _, part := range n.Parts {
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

func (b *shScriptBuilder) call(node *syntax.CallExpr) {
	b.calls++

	if len(node.Args) == 0 {
		return
	}

	if hasVariableOrCmdSubst(node.Args[0]) {
		b.opaque = true
		return
	}

	pcmd, _, err := b.dialect.parseCallExpr(node)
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

func (b *shScriptBuilder) add(text string, pcmd *ParsedCommand) {
	grant, ok := particleGrant(pcmd)
	b.particles = append(b.particles, Particle{
		Text:      text,
		Grant:     grant,
		Grantable: ok,
	})
}

func (b *shScriptBuilder) shell(pcmd ParsedCommand) {
	for i, arg := range pcmd.Args {
		if !shellCommandFlag.MatchString(arg) {
			continue
		}

		b.opaque = true

		if i+1 < len(pcmd.Args) {
			b.absorbNested(b.dialect.ParseScript(pcmd.Args[i+1]))
		}

		return
	}
}

func (b *shScriptBuilder) wrapped(pcmd ParsedCommand) {
	if len(pcmd.Args) == 0 {
		return
	}

	b.absorbNested(b.dialect.ParseScript(strings.Join(pcmd.Args, " ")))
}

func (b *shScriptBuilder) absorbNested(inner Script) {
	b.nested = append(b.nested, inner.DenyTexts()...)

	if inner.Opaque {
		b.opaque = true
	}
}
