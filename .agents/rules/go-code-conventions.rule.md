---
apiVersion: warp/v1alpha1
kind: Rule
metadata:
  name: go-code-conventions
  displayName: Go Code Conventions & Readability
  description: Enforces invariant hygiene (no redundant nil/zero guards), readable Go vertical formatting, and cohesive file/test layout
  labels:
    category: quality
spec:
  priority: 50
  triggers:
    globs:
      - "**/*.go"
    useWhen: Writing, refactoring, or reviewing Go code
---

# Go Code Conventions & Readability

Validate invariants once at construction boundaries (`New`, `Open`, `Validate`, `applyDefaults`) and trust them everywhere downstream, and write Go for human readers rather than token compression.

1. **No dead `nil` or zero-value guards on guaranteed fields**:
   - When a constructor or configuration validator guarantees a field, dependency, or helper return value is non-nil (or positive), use it directly without defensive `if s.dep == nil` or `if c.timeout > 0` branches.
   - Redundant guards obscure the real contract, mislead readers into thinking the dependency is optional, and create unreachable error branches.
2. **Never disguise missing internal state as a caller error**:
   - Do not return caller-facing validation errors (such as `ErrInvalidArgument`) for an uninitialized struct field. If a test constructs a bare struct literal bypassing `New`, initialize the required field in the test fixture rather than polluting production methods with fallback error branches.
3. **Guard only genuinely optional state — and match comments to reality**:
   - Check for `nil` or zero only when absence is a valid, reachable runtime state (e.g., an optional callback hook, `Option` variadic slice entries, or nullable wire fields).
   - Never document a field as `"zero disables X"` or `"nil means Y"` unless callers can actually configure that state through the public API.
4. **Readable vertical formatting (beyond `gofmt`, enforced on changed lines by `lll` + `wsl_v5`)**:
   - **Hard 120-character line limit**: never write code lines longer than 120 characters (verified mechanically via `golangci-lint run --new --enable=lll,wsl_v5 ./...` against `.golangci.yaml`).
   - **Multi-line composite literals**: any struct literal with **3+ fields** (or any nested struct/slice/map literal) must place each field on its own line. Never pack multi-field returns like `return RunResult{Session: a, Usage: b, Quota: c}, nil` onto one line.
   - **Logical blank lines inside functions and tests**: separate top-level declarations with blank lines, and separate distinct phases inside functions and tests (arrange/setup, act/mutations, assertions, and control-flow blocks `if`/`for`/`switch`/`select`/`defer`/`go`/`return`) with blank lines. Never write a wall of 10+ consecutive unspaced statements.
   - **Multi-clause boolean conditions**: split 3+ `&&`/`||` clauses across lines (one clause per line) instead of stretching an `if` condition across the screen.
   - **No cramped inline closures or multi-var initializers**: put non-trivial closures on multiple lines and declare distinct initialized values on separate lines (`first := store.New()` / `second := store.New()`, not `first, second := store.New(), store.New()`).

   ```go
   // Bad: packed multi-field return, zero phase spacing, 160+ char condition
   first, second := store.New(), store.New()
   first.SetHeaderMeta("v1", dir)
   a := testutils.NewApp(t, App(AppProps{Store: first}), 100, 40)
   if out := a.Text(); first.GetSlot().Active != nil || strings.Contains(out, "a") || strings.Contains(out, "b") || strings.Contains(out, "c") {
       t.Fatalf("unexpected: %s", out)
   }
   return RunResult{Session: st.GetSession().Session, Usage: st.GetUsage(), Quota: st.GetQuota()}, nil

   // Good: vertical breathing room, wrapped condition, multi-line struct literal
   first := store.New()
   second := store.New()
   first.SetHeaderMeta("v1", dir)

   a := testutils.NewApp(t, App(AppProps{Store: first}), 100, 40)

   out := a.Text()
   if first.GetSlot().Active != nil ||
       strings.Contains(out, "a") ||
       strings.Contains(out, "b") ||
       strings.Contains(out, "c") {
       t.Fatalf("unexpected: %s", out)
   }

   return RunResult{
       Session: st.GetSession().Session,
       Usage:   st.GetUsage(),
       Quota:   st.GetQuota(),
   }, nil
   ```
5. **Cohesive file layout and paired tests**:
   - Keep related types and helpers together in cohesive, domain-owning `.go` files rather than splitting every small helper or feature into its own tiny detached file.
   - Pair test files with the code files they cover (e.g., `foo.go` ↔ `foo_test.go`, or the existing package `<pkg>_test.go`). Add new regression tests to the existing paired `*_test.go` file instead of creating standalone one-off `*_test.go` files.
