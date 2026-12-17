package components

import (
	"strings"

	"github.com/alecthomas/chroma/v3"
	pwshsyntax "github.com/masterkeysrd/pwsh/syntax"
)

func highlightPwsh(cmd string, kinds []chroma.TokenType) bool {
	parser := pwshsyntax.NewParser(
		pwshsyntax.KeepComments(true),
		pwshsyntax.Variant(pwshsyntax.LangLatest),
	)

	block, err := parser.ParseString(cmd, "")
	if err != nil {
		return false
	}

	h := pwshHighlight{cmd: cmd, kinds: kinds}
	pwshsyntax.Walk(block, h.visit)

	for _, c := range block.Comments {
		h.node(c, chroma.Comment)
	}

	return true
}

type pwshHighlight struct {
	shellHighlight
}

func (h pwshHighlight) node(n pwshsyntax.Node, k chroma.TokenType) {
	if n == nil || !n.Pos().IsValid() || !n.End().IsValid() {
		return
	}

	h.paint(int(n.Pos().Offset), int(n.End().Offset), k)
}

func (h pwshHighlight) token(p pwshsyntax.Pos, k chroma.TokenType, choices ...string) {
	if !p.IsValid() {
		return
	}

	i := int(p.Offset)
	if i < 0 || i >= len(h.cmd) {
		return
	}

	for _, s := range choices {
		if i+len(s) <= len(h.cmd) && strings.EqualFold(h.cmd[i:i+len(s)], s) {
			h.paint(i, i+len(s), k)
			return
		}
	}
}

func (h pwshHighlight) paintCharBetween(start, end pwshsyntax.Pos, ch byte, k chroma.TokenType) {
	if !start.IsValid() || !end.IsValid() {
		return
	}

	sOff := int(start.Offset)
	eOff := min(int(end.Offset), len(h.cmd))

	for i := sOff; i < eOff; i++ {
		if h.cmd[i] == ch {
			h.paint(i, i+1, k)
		}
	}
}

func (h pwshHighlight) paintStmtSemicolons(stmts []pwshsyntax.Stmt) {
	for i := 0; i+1 < len(stmts); i++ {
		if stmts[i] != nil && stmts[i+1] != nil {
			h.paintCharBetween(stmts[i].End(), stmts[i+1].Pos(), ';', chroma.Operator)
		}
	}
}

func (h pwshHighlight) visit(n pwshsyntax.Node) bool {
	const op = chroma.Operator
	const kw = chroma.KeywordReserved

	switch v := n.(type) {
	case *pwshsyntax.ScriptBlock:
		h.paintStmtSemicolons(v.Stmts)
	case *pwshsyntax.StmtBlock:
		h.token(v.LBrace, op, "{")
		h.token(v.RBrace, op, "}")
		h.paintStmtSemicolons(v.Stmts)
	case *pwshsyntax.NamedBlock:
		h.token(v.NamePos, kw, v.Kind.String())
		h.token(v.LBrace, op, "{")
		h.token(v.RBrace, op, "}")
		h.paintStmtSemicolons(v.Stmts)
	case *pwshsyntax.ParamBlock:
		h.token(v.StartPos, kw, "param")
	case *pwshsyntax.UsingStmt:
		h.token(v.StartPos, kw, "using")
	case *pwshsyntax.Pipeline:
		for i := 0; i+1 < len(v.Elements); i++ {
			if v.Elements[i] != nil && v.Elements[i+1] != nil {
				h.paintCharBetween(v.Elements[i].End(), v.Elements[i+1].Pos(), '|', op)
			}
		}

		if v.Background {
			h.token(v.BackgroundPos, op, "&")
		}
	case *pwshsyntax.PipelineChain:
		h.token(v.OpPos, op, v.Op.String())

		if v.Background {
			h.token(v.BackgroundPos, op, "&")
		}
	case *pwshsyntax.Command:
		if v.InvocationOp != pwshsyntax.InvokeNone {
			h.token(v.InvocationPos, op, v.InvocationOp.String())
		}

		if len(v.Elements) > 0 {
			if _, ok := v.StaticName(); ok {
				h.node(v.Elements[0], chroma.NameFunction)
			}
		}
	case *pwshsyntax.CommandParameter:
		if v.Arg != nil && v.Arg.Pos().IsValid() && v.StartPos.IsValid() {
			h.paint(int(v.StartPos.Offset), int(v.Arg.Pos().Offset), chroma.KeywordType)
		} else {
			h.node(v, chroma.KeywordType)
		}
	case *pwshsyntax.Redirection:
		if v.IsMerge() {
			h.node(v, op)
		} else if v.Target != nil && v.StartPos.IsValid() && v.Target.Pos().IsValid() {
			end := int(v.Target.Pos().Offset)
			for end > int(v.StartPos.Offset) && end <= len(h.cmd) && (h.cmd[end-1] == ' ' || h.cmd[end-1] == '\t') {
				end--
			}

			h.paint(int(v.StartPos.Offset), end, op)
		}
	case *pwshsyntax.VariableExpr:
		h.node(v, chroma.NameVariable)
	case *pwshsyntax.StringLit, *pwshsyntax.ExpandableString:
		h.node(n, chroma.LiteralString)
	case *pwshsyntax.Comment:
		h.node(v, chroma.Comment)
	case *pwshsyntax.TypeExpr:
		h.node(v, chroma.KeywordType)
	case *pwshsyntax.AssignmentStmt:
		h.token(v.OpPos, op, v.Op.String())
	case *pwshsyntax.BinaryExpr:
		h.token(v.OpPos, op, v.Op.String())
	case *pwshsyntax.UnaryExpr:
		h.token(v.OpPos, op, v.Op.String())
	case *pwshsyntax.TernaryExpr:
		h.token(v.Question, op, "?")
		h.token(v.Colon, op, ":")
	case *pwshsyntax.MemberExpr:
		h.token(v.OpPos, op, v.Op.String())
	case *pwshsyntax.InvokeMemberExpr:
		h.token(v.OpPos, op, v.Op.String())
		h.token(v.LParen, op, "(")
		h.token(v.RParen, op, ")")

		if _, ok := v.StaticMemberName(); ok {
			h.node(v.Member, chroma.NameFunction)
		}
	case *pwshsyntax.SubExpr:
		h.node(v, chroma.Text)
		h.token(v.StartPos, op, "$(")

		if v.EndPos.IsValid() && v.EndPos.Offset > 0 {
			h.paint(int(v.EndPos.Offset)-1, int(v.EndPos.Offset), op)
		}

		h.paintStmtSemicolons(v.Stmts)
	case *pwshsyntax.ArrayExpr:
		h.token(v.StartPos, op, "@(")

		if v.EndPos.IsValid() && v.EndPos.Offset > 0 {
			h.paint(int(v.EndPos.Offset)-1, int(v.EndPos.Offset), op)
		}

		h.paintStmtSemicolons(v.Stmts)
	case *pwshsyntax.HashtableExpr:
		h.token(v.StartPos, op, "@{")

		if v.EndPos.IsValid() && v.EndPos.Offset > 0 {
			h.paint(int(v.EndPos.Offset)-1, int(v.EndPos.Offset), op)
		}
	case *pwshsyntax.ParenExpr:
		h.token(v.LParen, op, "(")
		h.token(v.RParen, op, ")")
	case *pwshsyntax.ScriptBlockExpr:
		h.token(v.LBrace, op, "{")
		h.token(v.RBrace, op, "}")
	case *pwshsyntax.IfStmt:
		for _, cl := range v.Clauses {
			h.token(cl.KeywordPos, kw, "elseif", "if")
		}

		h.token(v.ElsePos, kw, "else")
	case *pwshsyntax.ForStmt:
		h.token(v.ForPos, kw, "for")
	case *pwshsyntax.ForEachStmt:
		h.token(v.ForEachPos, kw, "foreach")
		h.token(v.InPos, kw, "in")
	case *pwshsyntax.WhileStmt:
		h.token(v.WhilePos, kw, "while")
	case *pwshsyntax.DoStmt:
		h.token(v.DoPos, kw, "do")
		h.token(v.CondPos, kw, "until", "while")
	case *pwshsyntax.SwitchStmt:
		h.token(v.SwitchPos, kw, "switch")
		h.token(v.LBrace, op, "{")
		h.token(v.RBrace, op, "}")

		for _, cl := range v.Clauses {
			if cl.Default {
				h.token(cl.StartPos, kw, "default")
			}
		}
	case *pwshsyntax.TryStmt:
		h.token(v.TryPos, kw, "try")

		for _, c := range v.Catches {
			h.token(c.CatchPos, kw, "catch")
		}

		h.token(v.FinallyPos, kw, "finally")
	case *pwshsyntax.TrapStmt:
		h.token(v.TrapPos, kw, "trap")
	case *pwshsyntax.FunctionDef:
		h.token(v.StartPos, kw, v.Kind.String())
		h.token(v.NamePos, chroma.NameFunction, v.Name)
	case *pwshsyntax.FlowControlStmt:
		h.token(v.StartPos, kw, v.Kind.String())
	case *pwshsyntax.DataStmt:
		h.token(v.StartPos, kw, "data")
	case *pwshsyntax.TypeDef:
		h.token(v.StartPos, kw, "class", "enum")
	}

	return true
}
