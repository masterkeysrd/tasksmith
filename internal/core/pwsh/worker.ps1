$ErrorActionPreference = 'Stop'

$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[Console]::InputEncoding = $utf8NoBom
[Console]::OutputEncoding = $utf8NoBom

# ---------------------------------------------------------------------------
# AST type references
# ---------------------------------------------------------------------------

$tPipeChain  = 'System.Management.Automation.Language.PipelineChainAst' -as [type]
$tCmd        = [System.Management.Automation.Language.CommandAst]
$tCmdExpr    = [System.Management.Automation.Language.CommandExpressionAst]
$tPipe       = [System.Management.Automation.Language.PipelineAst]
$tParam      = [System.Management.Automation.Language.CommandParameterAst]
$tArrLit     = [System.Management.Automation.Language.ArrayLiteralAst]
$tStrConst   = [System.Management.Automation.Language.StringConstantExpressionAst]
$tExpStr     = [System.Management.Automation.Language.ExpandableStringExpressionAst]
$tConst      = [System.Management.Automation.Language.ConstantExpressionAst]
$tVar        = [System.Management.Automation.Language.VariableExpressionAst]
$tScriptBlk  = [System.Management.Automation.Language.ScriptBlockExpressionAst]
$tFileRedir  = [System.Management.Automation.Language.FileRedirectionAst]
$tMergeRedir = [System.Management.Automation.Language.MergingRedirectionAst]
$tInvokeMem  = [System.Management.Automation.Language.InvokeMemberExpressionAst]
$tMember     = [System.Management.Automation.Language.MemberExpressionAst]
$tTypeExpr   = [System.Management.Automation.Language.TypeExpressionAst]
$tAssign     = [System.Management.Automation.Language.AssignmentStatementAst]
$tSubExpr    = [System.Management.Automation.Language.SubExpressionAst]
$tIfStmt     = [System.Management.Automation.Language.IfStatementAst]
$tExitStmt   = [System.Management.Automation.Language.ExitStatementAst]
$tBinExpr    = [System.Management.Automation.Language.BinaryExpressionAst]

$tControlFlow = @(
    [System.Management.Automation.Language.IfStatementAst]
    [System.Management.Automation.Language.ForStatementAst]
    [System.Management.Automation.Language.ForEachStatementAst]
    [System.Management.Automation.Language.WhileStatementAst]
    [System.Management.Automation.Language.DoWhileStatementAst]
    [System.Management.Automation.Language.DoUntilStatementAst]
    [System.Management.Automation.Language.SwitchStatementAst]
    [System.Management.Automation.Language.TryStatementAst]
    [System.Management.Automation.Language.TrapStatementAst]
    [System.Management.Automation.Language.FunctionDefinitionAst]
    [System.Management.Automation.Language.DataStatementAst]
)

$tkAmp = [System.Management.Automation.Language.TokenKind]::Ampersand
$tkDot = [System.Management.Automation.Language.TokenKind]::Dot
$tkIne = [System.Management.Automation.Language.TokenKind]::Ine
$tkIgt = [System.Management.Automation.Language.TokenKind]::Igt

# ---------------------------------------------------------------------------
# Benign .NET member allowlists (everything else fails closed as HasDotNetCall)
# ---------------------------------------------------------------------------

$safeInstanceMethods = @{
    'trim'             = $true
    'trimstart'        = $true
    'trimend'          = $true
    'replace'          = $true
    'split'            = $true
    'substring'        = $true
    'tolower'          = $true
    'tolowerinvariant' = $true
    'toupper'          = $true
    'toupperinvariant' = $true
    'contains'         = $true
    'startswith'       = $true
    'endswith'         = $true
    'indexof'          = $true
    'lastindexof'      = $true
    'padleft'          = $true
    'padright'         = $true
}

$safeStaticProps = @{
    'environment::currentdirectory'         = $true
    'system.environment::currentdirectory'  = $true
    'environment::newline'                  = $true
    'system.environment::newline'           = $true
    'environment::osversion'                = $true
    'system.environment::osversion'         = $true
    'environment::processorcount'           = $true
    'system.environment::processorcount'    = $true
    'environment::is64bitoperatingsystem'   = $true
    'system.environment::is64bitoperatingsystem' = $true
    'environment::is64bitprocess'           = $true
    'system.environment::is64bitprocess'    = $true
    'path::directoryseparatorchar'          = $true
    'io.path::directoryseparatorchar'       = $true
    'system.io.path::directoryseparatorchar' = $true
    'path::altdirectoryseparatorchar'       = $true
    'io.path::altdirectoryseparatorchar'    = $true
    'system.io.path::altdirectoryseparatorchar' = $true
    'path::pathseparator'                   = $true
    'io.path::pathseparator'                = $true
    'system.io.path::pathseparator'         = $true
}

# ---------------------------------------------------------------------------
# AST classification helpers
# ---------------------------------------------------------------------------

function Test-SafeInstanceMethod {
    param($Node)

    if ($Node.Static -or -not ($Node.Member -is $tStrConst)) {
        return $false
    }

    return $safeInstanceMethods.ContainsKey($Node.Member.Value.ToLowerInvariant())
}

function Test-SafeStaticProperty {
    param($Node)

    if (-not $Node.Static) {
        return $false
    }

    if (-not ($Node.Expression -is $tTypeExpr) -or -not ($Node.Member -is $tStrConst)) {
        return $false
    }

    $curr = $Node.Parent
    while ($null -ne $curr) {
        if (($curr -is $tAssign) -and [object]::ReferenceEquals($curr.Left, $Node)) {
            return $false
        }
        $curr = $curr.Parent
    }

    $key = ($Node.Expression.TypeName.FullName + '::' + $Node.Member.Value).ToLowerInvariant()
    return $safeStaticProps.ContainsKey($key)
}

function Test-ControlFlowAst {
    param($Node)

    foreach ($cfType in $tControlFlow) {
        if ($Node -is $cfType) {
            return $true
        }
    }

    return $false
}

function Test-LastExitCodeVar {
    param($Expr)

    return ($Expr -is $tVar) -and
        (-not $Expr.Splatted) -and
        ([string]::IsNullOrEmpty($Expr.VariablePath.DriveName)) -and
        ($Expr.VariablePath.UserPath -ieq 'LASTEXITCODE')
}

function Test-SimpleExitStmt {
    param($Stmt)

    if (-not ($Stmt -is $tExitStmt)) {
        return $false
    }

    if ($null -eq $Stmt.Pipeline) {
        return $true
    }

    if (-not ($Stmt.Pipeline -is $tPipe) -or $Stmt.Pipeline.PipelineElements.Count -ne 1) {
        return $false
    }

    $elem = $Stmt.Pipeline.PipelineElements[0]
    if (-not ($elem -is $tCmdExpr) -or $elem.Redirections.Count -ne 0) {
        return $false
    }

    return (Test-LastExitCodeVar $elem.Expression) -or ($elem.Expression -is $tConst)
}

function Test-ExitCodeGuardAst {
    param($Node)

    if (-not ($Node -is $tIfStmt)) {
        return $false
    }

    if ($Node.Clauses.Count -ne 1 -or $null -ne $Node.ElseClause) {
        return $false
    }

    $cond = $Node.Clauses[0].Item1
    $body = $Node.Clauses[0].Item2

    if (-not ($cond -is $tPipe) -or $cond.PipelineElements.Count -ne 1) {
        return $false
    }

    $condElem = $cond.PipelineElements[0]
    if (-not ($condElem -is $tCmdExpr) -or $condElem.Redirections.Count -ne 0) {
        return $false
    }

    $bin = $condElem.Expression
    if (-not ($bin -is $tBinExpr)) {
        return $false
    }

    if ($bin.Operator -ne $tkIne -and $bin.Operator -ne $tkIgt) {
        return $false
    }

    if (-not (Test-LastExitCodeVar $bin.Left)) {
        return $false
    }

    if (-not ($bin.Right -is $tConst) -or ($bin.Right.Value -ne 0)) {
        return $false
    }

    if ($null -ne $body.Traps -and $body.Traps.Count -gt 0) {
        return $false
    }

    if ($body.Statements.Count -ne 1) {
        return $false
    }

    return Test-SimpleExitStmt $body.Statements[0]
}

function Test-SimpleCommandStatement {
    param($Stmt)

    if (Test-ExitCodeGuardAst $Stmt) {
        return $true
    }

    if (Test-SimpleExitStmt $Stmt) {
        return $true
    }

    if ($null -ne $tPipeChain -and ($Stmt -is $tPipeChain)) {
        if ($Stmt.Background) {
            return $false
        }

        return (Test-SimpleCommandStatement $Stmt.LhsPipelineChain) -and
            (Test-SimpleCommandStatement $Stmt.RhsPipeline)
    }

    if ($Stmt -is $tPipe) {
        if ($Stmt.PSObject.Properties['Background'] -and $Stmt.Background) {
            return $false
        }

        if ($Stmt.PipelineElements.Count -eq 0) {
            return $false
        }

        foreach ($el in $Stmt.PipelineElements) {
            if (-not ($el -is $tCmd)) {
                return $false
            }
        }

        return $true
    }

    return $false
}

# ---------------------------------------------------------------------------
# Command, element, and redirection conversion
# ---------------------------------------------------------------------------

function Convert-Redirection {
    param($Redir)

    if ($Redir -is $tFileRedir) {
        $loc = $Redir.Location
        $isDyn = $true
        $lit = ''

        if ($loc -is $tStrConst) {
            $isDyn = $false
            $lit = $loc.Value
        } elseif (($loc -is $tExpStr) -and ($loc.NestedExpressions.Count -eq 0)) {
            $isDyn = $false
            $lit = $loc.Value
        } elseif (($loc -is $tVar) -and ($loc.VariablePath.UserPath -ieq 'null')) {
            $isDyn = $false
            $lit = '$null'
        }

        return @{
            stream         = [string]$Redir.FromStream
            target         = $loc.Extent.Text
            target_literal = $lit
            append         = [bool]$Redir.Append
            is_dynamic     = $isDyn
        }
    }

    if ($Redir -is $tMergeRedir) {
        return @{
            stream    = [string]$Redir.FromStream
            to_stream = [string]$Redir.ToStream
        }
    }

    return $null
}

function Add-CommandElement {
    param($List, $Element)

    if ($Element -is $tParam) {
        $pText = $Element.Extent.Text
        if ($null -ne $Element.Argument) {
            $pText = '-' + $Element.ParameterName
        }

        [void]$List.Add(@{
            text         = $pText
            value        = ('-' + $Element.ParameterName)
            is_literal   = $true
            is_parameter = $true
        })

        if ($null -ne $Element.Argument) {
            Add-CommandElement $List $Element.Argument
        }
        return
    }

    if ($Element -is $tArrLit) {
        $startIdx = $List.Count
        foreach ($item in $Element.Elements) {
            Add-CommandElement $List $item
        }
        for ($k = $startIdx + 1; $k -lt $List.Count; $k++) {
            $List[$k].is_array_cont = $true
        }
        return
    }

    if ($Element -is $tStrConst) {
        [void]$List.Add(@{
            text       = $Element.Extent.Text
            value      = $Element.Value
            is_literal = $true
        })
        return
    }

    if ($Element -is $tExpStr) {
        if ($Element.NestedExpressions.Count -eq 0) {
            [void]$List.Add(@{
                text       = $Element.Extent.Text
                value      = $Element.Value
                is_literal = $true
            })
            return
        }

        [void]$List.Add(@{
            text       = $Element.Extent.Text
            is_dynamic = $true
        })
        return
    }

    if ($Element -is $tConst) {
        [void]$List.Add(@{
            text       = $Element.Extent.Text
            value      = [string]$Element.Value
            is_literal = $true
        })
        return
    }

    if ($Element -is $tVar) {
        [void]$List.Add(@{
            text        = $Element.Extent.Text
            is_variable = $true
            is_splat    = [bool]$Element.Splatted
            is_dynamic  = $true
        })
        return
    }

    [void]$List.Add(@{
        text       = $Element.Extent.Text
        is_dynamic = $true
    })
}

function Get-NextOperator {
    param($Node)

    $pipe = $Node.Parent
    if (-not ($pipe -is $tPipe)) {
        return ''
    }

    $elems = $pipe.PipelineElements
    for ($i = 0; $i -lt ($elems.Count - 1); $i++) {
        if ([object]::ReferenceEquals($elems[$i], $Node)) {
            return '|'
        }
    }

    if ($null -ne $tPipeChain) {
        $curr = $pipe
        while ($curr.Parent -is $tPipeChain) {
            $chain = $curr.Parent
            if ([object]::ReferenceEquals($chain.LhsPipelineChain, $curr)) {
                if ([string]$chain.Operator -eq 'AndAnd') {
                    return '&&'
                }
                return '||'
            }
            $curr = $chain
        }
    }

    return ''
}

function Convert-CommandNode {
    param(
        $Node,
        [ref]$HasScriptBlockExec,
        [ref]$HasDynamicCall
    )

    $redirs = New-Object System.Collections.Generic.List[object]
    foreach ($r in $Node.Redirections) {
        $converted = Convert-Redirection $r
        if ($null -ne $converted) {
            [void]$redirs.Add($converted)
        }
    }

    $nextOp = Get-NextOperator $Node

    if ($Node -is $tCmdExpr) {
        return @{
            raw           = $Node.Extent.Text
            next_operator = $nextOp
            redirections  = $redirs
        }
    }

    $op = ''
    if ($Node.InvocationOperator -eq $tkAmp) {
        $op = '&'
    } elseif ($Node.InvocationOperator -eq $tkDot) {
        $op = '.'
    }

    $elems = New-Object System.Collections.Generic.List[object]
    foreach ($el in $Node.CommandElements) {
        Add-CommandElement $elems $el
    }

    $cmdName = ''
    $hasDynName = $false

    if ($Node.CommandElements.Count -gt 0) {
        $el0 = $Node.CommandElements[0]
        if ($el0 -is $tStrConst) {
            $cmdName = $el0.Value
        } elseif (($el0 -is $tExpStr) -and ($el0.NestedExpressions.Count -eq 0)) {
            $cmdName = $el0.Value
        } elseif ($el0 -is $tScriptBlk) {
            $hasDynName = $true
            if (($op -eq '&') -or ($op -eq '.')) {
                $HasScriptBlockExec.Value = $true
            } else {
                $HasDynamicCall.Value = $true
            }
        } else {
            $hasDynName = $true
            $HasDynamicCall.Value = $true
        }
    }

    $hasSplat = $false
    foreach ($e in $elems) {
        if ($e.is_splat) {
            $hasSplat = $true
            break
        }
    }

    return @{
        raw              = $Node.Extent.Text
        name             = $cmdName
        operator         = $op
        next_operator    = $nextOp
        elements         = $elems
        redirections     = $redirs
        has_dynamic_name = $hasDynName
        has_splatting    = $hasSplat
    }
}

function Convert-ScriptToAstSummary {
    param([string]$Source)

    $tokens = $null
    $errors = $null
    $ast = [System.Management.Automation.Language.Parser]::ParseInput($Source, [ref]$tokens, [ref]$errors)

    $errCount = 0
    if ($null -ne $errors) {
        $errCount = $errors.Count
    }

    if ($null -eq $ast) {
        return @{
            parse_errors = [Math]::Max(1, $errCount)
        }
    }

    $hasDotNet        = $false
    $hasDynCall       = $false
    $hasSBExec        = $false
    $hasAssign        = $false
    $hasEnvWrite      = $false
    $hasSubExpr       = $false
    $hasCtrlFlow      = $false
    $hasNonGuardCtrl  = $false
    $hasNonCmdStmt    = $false
    $envWrites        = New-Object System.Collections.Generic.List[string]

    foreach ($node in $ast.FindAll({ param($n) $true }, $true)) {
        if ($node -is $tInvokeMem) {
            if (-not (Test-SafeInstanceMethod $node)) {
                $hasDotNet = $true
            }
        } elseif (($node -is $tMember) -and $node.Static) {
            if (-not (Test-SafeStaticProperty $node)) {
                $hasDotNet = $true
            }
        } elseif ($node -is $tAssign) {
            $hasAssign = $true
            foreach ($v in $node.Left.FindAll({ param($x) $x -is $tVar }, $true)) {
                if ($v.VariablePath.DriveName -ieq 'Env') {
                    $hasEnvWrite = $true
                    $userPath = [string]$v.VariablePath.UserPath
                    if ($userPath -match '^[Ee][Nn][Vv]:(.+)$') {
                        [void]$envWrites.Add($Matches[1])
                    } elseif ($userPath.Length -gt 0) {
                        [void]$envWrites.Add($userPath)
                    }
                }
            }
        } elseif ($node -is $tSubExpr) {
            $hasSubExpr = $true
        } elseif (Test-ControlFlowAst $node) {
            $hasCtrlFlow = $true
            if (-not (Test-ExitCodeGuardAst $node)) {
                $hasNonGuardCtrl = $true
            }
        }
    }

    if ($null -ne $ast.ParamBlock -or
        $null -ne $ast.BeginBlock -or
        $null -ne $ast.ProcessBlock -or
        $null -ne $ast.DynamicParamBlock -or
        $null -eq $ast.EndBlock) {
        $hasNonCmdStmt = $true
    } else {
        if ($null -ne $ast.EndBlock.Traps -and $ast.EndBlock.Traps.Count -gt 0) {
            $hasNonCmdStmt = $true
        }

        foreach ($stmt in $ast.EndBlock.Statements) {
            if (-not (Test-SimpleCommandStatement $stmt)) {
                $hasNonCmdStmt = $true
                break
            }
        }
    }

    $cmds = New-Object System.Collections.Generic.List[object]
    $cmdNodes = $ast.FindAll({
        param($n)
        ($n -is $tCmd) -or (($n -is $tCmdExpr) -and ($n.Redirections.Count -gt 0))
    }, $true)

    foreach ($cn in $cmdNodes) {
        $converted = Convert-CommandNode -Node $cn -HasScriptBlockExec ([ref]$hasSBExec) -HasDynamicCall ([ref]$hasDynCall)
        [void]$cmds.Add($converted)
    }

    return @{
        parse_errors                   = $errCount
        commands                       = $cmds
        has_dotnet_call                = $hasDotNet
        has_dynamic_call               = $hasDynCall
        has_script_block_exec          = $hasSBExec
        has_assignment                 = $hasAssign
        has_env_write                  = $hasEnvWrite
        env_writes                     = $envWrites
        has_sub_expression             = $hasSubExpr
        has_control_flow               = $hasCtrlFlow
        control_flow_is_exit_guard_only = ($hasCtrlFlow -and -not $hasNonGuardCtrl)
        has_non_command_stmt           = $hasNonCmdStmt
    }
}

# ---------------------------------------------------------------------------
# Main NDJSON request/response loop
# ---------------------------------------------------------------------------

[Console]::Out.WriteLine('{"ready":true}')
[Console]::Out.Flush()

while ($null -ne ($line = [Console]::In.ReadLine())) {
    if ($line.Length -eq 0) {
        continue
    }

    try {
        $req = ConvertFrom-Json -InputObject $line
        $res = Convert-ScriptToAstSummary -Source ([string]$req.script)
        $outJson = ConvertTo-Json -InputObject $res -Compress -Depth 8
        [Console]::Out.WriteLine($outJson)
        [Console]::Out.Flush()
    } catch {
        $errObj = @{
            parse_errors = 1
            error        = $_.Exception.Message
        }
        [Console]::Out.WriteLine((ConvertTo-Json -InputObject $errObj -Compress))
        [Console]::Out.Flush()
    }
}
