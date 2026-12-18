package mobile

import (
	"cmp"
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var sensitive = regexp.MustCompile(`(?i)(authorization|cookie|bearer|password|api[-_]?key|token|secret)`)
var address = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s"'<>]+`)

type logKey struct{ source, app string }

func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "[redacted URL]"
	}

	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

func sanitize(text string) string {
	text = address.ReplaceAllStringFunc(text, safeURL)
	if sensitive.MatchString(text) {
		return "[redacted]"
	}

	if len(text) > 2048 {
		return strings.ToValidUTF8(text[:2045], "") + "…"
	}

	return text
}

func (m *mobile) handleReadDiagnostics(ctx context.Context, in readDiagnosticsInput) (*mcp.CallToolResult, error) {
	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	entries, err := d.driver.ReadDiagnostics(ctx, d.ID, in.Source, in.AppID, 100)
	if err != nil {
		return nil, err
	}

	key := logKey{in.Source, in.AppID}
	previous := d.cleared[key]

	recent := make([]driver.DiagnosticEntry, 0, min(len(entries), 100))
	for _, e := range entries[max(0, len(entries)-100):] {
		recent = append(recent, driver.DiagnosticEntry{Level: sanitize(e.Level), Text: sanitize(e.Text)})
	}

	if in.Clear {
		if d.cleared == nil || len(d.cleared) >= 100 {
			d.cleared = make(map[logKey][]driver.DiagnosticEntry)
		}
		d.cleared[key] = recent
	}
	for n := min(len(previous), len(recent)); n > 0; n-- {
		if slices.Equal(previous[len(previous)-n:], recent[:n]) {
			recent = recent[n:]
			break
		}
	}

	filter := strings.ToLower(in.Filter)
	var lines []string

	for _, e := range slices.Backward(recent) {
		if in.Level != "" && !strings.EqualFold(e.Level, in.Level) {
			continue
		}

		if strings.Contains(strings.ToLower(e.Text), filter) {
			lines = append(lines, sanitize(e.Level+": "+e.Text))
			if len(lines) == cmp.Or(in.Limit, 50) {
				break
			}
		}
	}

	return textResult(strings.Join(lines, "\n"), nil)
}
