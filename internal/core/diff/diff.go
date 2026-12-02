package diff

import (
	"fmt"
	"strings"
)

// Op represents the type of line edit operation in an edit script.
type Op int

const (
	// OpEqual indicates a line that is unchanged between both inputs.
	OpEqual Op = iota
	// OpDelete indicates a line deleted from the first input.
	OpDelete
	// OpInsert indicates a line inserted from the second input.
	OpInsert
)

// String returns a human-readable name for the edit operation.
func (op Op) String() string {
	switch op {
	case OpEqual:
		return "equal"
	case OpDelete:
		return "delete"
	case OpInsert:
		return "insert"
	default:
		return fmt.Sprintf("Op(%d)", int(op))
	}
}

// Edit represents a single line edit operation produced by [MyersDiff].
type Edit struct {
	Op   Op
	Line string
}

// hunk represents a contiguous group of edit operations with surrounding context.
type hunk struct {
	aStart, aLen int
	bStart, bLen int
	edits        []Edit
}

// FormatUnified compares contentA and contentB and returns a unified diff
// string with 3 lines of context. It normalizes "\r\n" line endings to "\n".
// If the contents are identical (after line splitting), it returns "".
func FormatUnified(nameA, nameB, contentA, contentB string) string {
	return formatUnified(nameA, nameB, MyersDiff(splitLines(contentA), splitLines(contentB)))
}

func UnifiedWithStats(nameA, nameB, contentA, contentB string) (string, int, int) {
	edits := MyersDiff(splitLines(contentA), splitLines(contentB))
	added, removed := editStats(edits)

	return formatUnified(nameA, nameB, edits), added, removed
}

func formatUnified(nameA, nameB string, edits []Edit) string {
	hunks := groupEdits(edits, 3)
	if len(hunks) == 0 {
		return ""
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n", nameA)
	fmt.Fprintf(&sb, "+++ %s\n", nameB)

	for _, h := range hunks {
		var aLenStr, bLenStr string
		if h.aLen == 1 {
			aLenStr = fmt.Sprintf("%d", h.aStart)
		} else {
			aLenStr = fmt.Sprintf("%d,%d", h.aStart, h.aLen)
		}

		if h.bLen == 1 {
			bLenStr = fmt.Sprintf("%d", h.bStart)
		} else {
			bLenStr = fmt.Sprintf("%d,%d", h.bStart, h.bLen)
		}

		fmt.Fprintf(&sb, "@@ -%s +%s @@\n", aLenStr, bLenStr)

		for _, e := range h.edits {
			switch e.Op {
			case OpEqual:
				sb.WriteString(" ")
				sb.WriteString(e.Line)
			case OpDelete:
				sb.WriteString("-")
				sb.WriteString(e.Line)
			case OpInsert:
				sb.WriteString("+")
				sb.WriteString(e.Line)
			}
			sb.WriteByte('\n')
		}
	}

	return sb.String()
}

// Stats computes the number of inserted ([OpInsert]) and deleted ([OpDelete])
// lines between contentA and contentB.
func Stats(contentA, contentB string) (added int, removed int) {
	return editStats(MyersDiff(splitLines(contentA), splitLines(contentB)))
}

func editStats(edits []Edit) (added, removed int) {
	for _, e := range edits {
		switch e.Op {
		case OpInsert:
			added++
		case OpDelete:
			removed++
		}
	}

	return added, removed
}

func MyersDiff(a, b []string) []Edit {
	edits := make([]Edit, 0, len(a)+len(b))
	const maxDistance = 4096
	maxHalf := maxDistance/2 + 1
	bufLen := 2*maxHalf + 3
	vf := make([]int, bufLen)
	vb := make([]int, bufLen)

	return myersDiffRec(a, b, vf, vb, maxHalf, edits)
}

func appendEditLines(edits []Edit, lines []string, op Op) []Edit {
	for _, line := range lines {
		edits = append(edits, Edit{Op: op, Line: line})
	}

	return edits
}

func myersDiffRec(a, b []string, vf, vb []int, maxHalf int, edits []Edit) []Edit {
	prefix := 0
	for prefix < min(len(a), len(b)) && a[prefix] == b[prefix] {
		prefix++
	}
	i, j := len(a), len(b)
	for i > prefix && j > prefix && a[i-1] == b[j-1] {
		i--
		j--
	}

	edits = appendEditLines(edits, a[:prefix], OpEqual)
	midA, midB := a[prefix:i], b[prefix:j]

	switch {
	case len(midA) == 0:
		edits = appendEditLines(edits, midB, OpInsert)
	case len(midB) == 0:
		edits = appendEditLines(edits, midA, OpDelete)
	default:
		if s, ok := findMiddleSnake(midA, midB, vf, vb, maxHalf); ok {
			edits = myersDiffRec(midA[:s.x0], midB[:s.y0], vf, vb, maxHalf, edits)
			edits = appendEditLines(edits, midA[s.x0:s.x1], OpEqual)
			edits = myersDiffRec(midA[s.x1:], midB[s.y1:], vf, vb, maxHalf, edits)
		} else {
			edits = appendEditLines(edits, midA, OpDelete)
			edits = appendEditLines(edits, midB, OpInsert)
		}
	}

	return appendEditLines(edits, a[i:], OpEqual)
}

type snake struct {
	x0, y0 int
	x1, y1 int
}

// findMiddleSnake implements Myers' linear-space middle-snake search (1986 §4b).
// Callers must pass non-empty slices whose first and last elements already differ.
func findMiddleSnake(a, b []string, vf, vb []int, maxHalf int) (snake, bool) {
	n, m := len(a), len(b)

	delta := n - m
	if delta > 2*maxHalf || delta < -2*maxHalf {
		return snake{}, false
	}

	odd := delta&1 != 0
	half := min((n+m+1)/2, maxHalf)
	offset := half + 1

	vf[offset+1] = 0
	vb[offset+1] = 0

	for d := 0; d <= half; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && vf[offset+k-1] < vf[offset+k+1]) {
				x = vf[offset+k+1]
			} else {
				x = vf[offset+k-1] + 1
			}
			y := x - k
			x0, y0 := x, y
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			vf[offset+k] = x

			if odd {
				c := delta - k
				if c >= -(d-1) && c <= d-1 && x0 <= n && y0 <= m && x+vb[offset+c] >= n {
					if (x0 == n && y0 == m) || (x == 0 && y == 0) {
						return snake{}, false
					}

					return snake{x0: x0, y0: y0, x1: x, y1: y}, true
				}
			}
		}

		for c := -d; c <= d; c += 2 {
			var u int
			if c == -d || (c != d && vb[offset+c-1] < vb[offset+c+1]) {
				u = vb[offset+c+1]
			} else {
				u = vb[offset+c-1] + 1
			}
			w := u - c
			u0, w0 := u, w
			for u < n && w < m && a[n-1-u] == b[m-1-w] {
				u++
				w++
			}
			vb[offset+c] = u

			if !odd {
				k := delta - c
				if k >= -d && k <= d && u0 <= n && w0 <= m && vf[offset+k]+u >= n {
					sx, sy := n-u, m-w

					tx, ty := n-u0, m-w0
					if sx < 0 || sy < 0 || (sx == n && sy == m) || (tx == 0 && ty == 0) {
						return snake{}, false
					}

					return snake{x0: sx, y0: sy, x1: tx, y1: ty}, true
				}
			}
		}
	}

	return snake{}, false
}

// groupEdits clusters edits into hunks with up to context unchanged lines.
func groupEdits(edits []Edit, context int) []hunk {
	var hunks []hunk

	n := len(edits)
	if n == 0 {
		return nil
	}

	lineA, lineB := 1, 1
	i := 0

	for i < n {
		for i < n && edits[i].Op == OpEqual {
			lineA++
			lineB++
			i++
		}

		if i == n {
			break
		}

		hunkStart := i
		preContextStart := max(hunkStart-context, 0)
		hunkAStart := lineA - (hunkStart - preContextStart)
		hunkBStart := lineB - (hunkStart - preContextStart)

		lastEditIdx := i
		for i < n {
			if edits[i].Op != OpEqual {
				lastEditIdx = i
			}

			if i-lastEditIdx > 2*context {
				break
			}
			i++
		}

		hunkEnd := min(min(lastEditIdx+1+context, i), n)

		hunkEdits := edits[preContextStart:hunkEnd]

		var hunkALen, hunkBLen int

		for _, e := range hunkEdits {
			switch e.Op {
			case OpEqual:
				hunkALen++
				hunkBLen++
			case OpDelete:
				hunkALen++
			case OpInsert:
				hunkBLen++
			}
		}

		hunks = append(hunks, hunk{
			aStart: hunkAStart,
			aLen:   hunkALen,
			bStart: hunkBStart,
			bLen:   hunkBLen,
			edits:  hunkEdits,
		})

		for j := hunkStart; j < hunkEnd; j++ {
			switch edits[j].Op {
			case OpEqual:
				lineA++
				lineB++
			case OpDelete:
				lineA++
			case OpInsert:
				lineB++
			}
		}
		i = hunkEnd
	}

	return hunks
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")

	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	return lines
}

// Merge3 performs a line-based three-way merge using ancestor as the common base
// between left and right. It returns the merged lines and a boolean reporting
// whether an overlapping conflict was detected.
func Merge3(ancestor, left, right []string) ([]string, bool) {
	matchA := buildMatches(ancestor, left)
	matchC := buildMatches(ancestor, right)

	var result []string
	hasConflict := false

	prevA := -1
	prevC := -1

	i := 0
	n := len(ancestor)

	for i < n {
		if matchA[i] != -1 && matchC[i] != -1 {
			currA := matchA[i]
			currC := matchC[i]

			insA := left[prevA+1 : currA]
			insC := right[prevC+1 : currC]

			switch {
			case len(insA) > 0 && len(insC) > 0:
				if equalSlices(insA, insC) {
					result = append(result, insA...)
				} else {
					hasConflict = true
				}
			case len(insA) > 0:
				result = append(result, insA...)
			case len(insC) > 0:
				result = append(result, insC...)
			}

			result = append(result, ancestor[i])

			prevA = currA
			prevC = currC
			i++
		} else {
			start := i
			for i < n && (matchA[i] == -1 || matchC[i] == -1) {
				i++
			}
			end := i

			nextA := len(left)
			if end < n && matchA[end] != -1 {
				nextA = matchA[end]
			}

			nextC := len(right)
			if end < n && matchC[end] != -1 {
				nextC = matchC[end]
			}

			hunkAncestor := ancestor[start:end]
			hunkLeft := left[prevA+1 : nextA]
			hunkRight := right[prevC+1 : nextC]

			leftChanged := !equalSlices(hunkAncestor, hunkLeft)
			rightChanged := !equalSlices(hunkAncestor, hunkRight)

			switch {
			case leftChanged && rightChanged:
				if equalSlices(hunkLeft, hunkRight) {
					result = append(result, hunkLeft...)
				} else {
					hasConflict = true
				}
			case leftChanged:
				result = append(result, hunkLeft...)
			case rightChanged:
				result = append(result, hunkRight...)
			default:
				result = append(result, hunkAncestor...)
			}

			prevA = nextA - 1
			prevC = nextC - 1
		}
	}

	insA := left[prevA+1:]

	insC := right[prevC+1:]
	switch {
	case len(insA) > 0 && len(insC) > 0:
		if equalSlices(insA, insC) {
			result = append(result, insA...)
		} else {
			hasConflict = true
		}
	case len(insA) > 0:
		result = append(result, insA...)
	case len(insC) > 0:
		result = append(result, insC...)
	}

	return result, hasConflict
}

func buildMatches(src, dst []string) []int {
	edits := MyersDiff(src, dst)

	matches := make([]int, len(src))
	for i := range matches {
		matches[i] = -1
	}

	srcIdx := 0
	dstIdx := 0

	for _, e := range edits {
		switch e.Op {
		case OpEqual:
			matches[srcIdx] = dstIdx
			srcIdx++
			dstIdx++
		case OpDelete:
			srcIdx++
		case OpInsert:
			dstIdx++
		}
	}

	return matches
}

func equalSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}
