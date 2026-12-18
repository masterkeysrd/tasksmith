package browser

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

type entry struct{ level, text string }

type ring struct {
	entries     [200]entry
	next, count int
}

type diagnostics struct {
	mu               sync.Mutex
	console, network ring
}

var sensitive = regexp.MustCompile(`(?i)(authorization|cookie|bearer|password|api[-_]?key|token|secret)`)
var address = regexp.MustCompile(`(?i)https?://[^\s"'<>]+`)

func safeURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "[redacted URL]"
	}

	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

func (r *ring) push(level, text string) {
	if sensitive.MatchString(text) {
		text = "[redacted]"
	}

	if len(text) > 2048 {
		text = text[:2048] + "…"
	}

	r.entries[r.next] = entry{level, text}
	r.next = (r.next + 1) % len(r.entries)
	r.count = min(r.count+1, len(r.entries))
}

type remoteValue struct {
	Value               json.RawMessage
	Description         string
	UnserializableValue string
}

func (v remoteValue) String() string {
	var text string
	if len(v.Value) > 0 {
		if json.Unmarshal(v.Value, &text) == nil {
			return text
		}

		return string(v.Value)
	}

	if v.UnserializableValue != "" {
		return v.UnserializableValue
	}

	return v.Description
}

func (d *diagnostics) record(m message) {
	d.mu.Lock()
	defer d.mu.Unlock()

	switch m.Method {
	case "Runtime.consoleAPICalled":
		var event struct {
			Type string
			Args []remoteValue
		}
		if json.Unmarshal(m.Params, &event) != nil {
			return
		}

		parts := make([]string, len(event.Args))
		for i, v := range event.Args {
			parts[i] = v.String()
		}

		d.console.push(event.Type, address.ReplaceAllStringFunc(strings.Join(parts, " "), safeURL))
	case "Runtime.exceptionThrown":
		var event struct {
			ExceptionDetails struct {
				Text      string
				Exception remoteValue
			}
		}
		if json.Unmarshal(m.Params, &event) != nil {
			return
		}

		details := event.ExceptionDetails
		d.console.push("error", address.ReplaceAllStringFunc(details.Text+" "+details.Exception.String(), safeURL))
	case "Network.requestWillBeSent":
		var event struct {
			Request   struct{ Method, URL string }
			Timestamp float64
		}
		if json.Unmarshal(m.Params, &event) == nil {
			r := event.Request
			d.network.push("request", fmt.Sprintf("%s %s @%.3f", r.Method, safeURL(r.URL), event.Timestamp))
		}
	case "Network.responseReceived":
		var event struct {
			Response struct {
				URL, MimeType string
				Status        int
			}
			Timestamp float64
		}
		if json.Unmarshal(m.Params, &event) == nil {
			r := event.Response
			d.network.push(
				"response",
				fmt.Sprintf("%d %s %s @%.3f", r.Status, safeURL(r.URL), r.MimeType, event.Timestamp),
			)
		}
	case "Network.loadingFailed":
		var event struct {
			ErrorText string
			Timestamp float64
		}
		if json.Unmarshal(m.Params, &event) == nil {
			text := address.ReplaceAllStringFunc(event.ErrorText, safeURL)
			d.network.push("error", fmt.Sprintf("%s @%.3f", text, event.Timestamp))
		}
	}
}

func (d *diagnostics) read(source, level, filter string, clearLog bool, limit int) string {
	d.mu.Lock()
	defer d.mu.Unlock()

	r := &d.console
	if source == "network" {
		r = &d.network
	}

	filter = strings.ToLower(filter)
	var lines []string
	for i := 1; i <= r.count && len(lines) < limit; i++ {
		e := r.entries[(r.next+len(r.entries)-i)%len(r.entries)]
		if level != "" && !strings.EqualFold(level, e.level) {
			continue
		}

		if strings.Contains(strings.ToLower(e.text), filter) {
			lines = append(lines, e.level+": "+e.text)
		}
	}

	if clearLog {
		*r = ring{}
	}

	return strings.Join(lines, "\n")
}
