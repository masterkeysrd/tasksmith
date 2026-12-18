package ios

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
)

func (d *simctl) ReadDiagnostics(
	ctx context.Context,
	id, source, app string,
	limit int,
) ([]driver.DiagnosticEntry, error) {
	if limit < 1 || limit > 100 {
		return nil, errors.New("invalid diagnostics limit")
	}

	if source == "crashes" {
		return crashReports(ctx, id, app, limit)
	}

	if source != "logs" {
		return nil, errors.New("invalid diagnostics source")
	}

	args := []string{"spawn", id, "log", "show", "--last", "5m", "--style", "compact"}
	if app != "" {
		args = append(args, "--predicate", fmt.Sprintf("subsystem == %q OR eventMessage CONTAINS %q", app, app))
	}

	data, err := d.run(ctx, args...)
	if err != nil {
		return nil, err
	}

	return logEntries(data, limit), nil
}

func logEntries(data []byte, limit int) []driver.DiagnosticEntry {
	var entries []driver.DiagnosticEntry
	for len(data) > 0 && len(entries) < limit {
		i := bytes.LastIndexByte(data, '\n')
		line := strings.TrimSpace(string(data[i+1:]))
		data = data[:max(0, i)]

		if line == "" ||
			strings.HasPrefix(line, "Timestamp") ||
			strings.HasPrefix(line, "Filtering the log") {
			continue
		}
		level := "info"

		fields := strings.Fields(line)
		if len(fields) > 2 {
			switch fields[2] {
			case "E", "Error":
				level = "error"
			case "F", "Fault":
				level = "fatal"
			case "Db", "Debug":
				level = "debug"
			}
		}
		entries = append(entries, driver.DiagnosticEntry{Level: level, Text: line})
	}
	slices.Reverse(entries)

	return entries
}

func crashReports(ctx context.Context, id, app string, limit int) ([]driver.DiagnosticEntry, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, "Library", "Logs", "DiagnosticReports")

	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}
	var reports []os.FileInfo
	cutoff := time.Now().Add(-7 * 24 * time.Hour)

	for _, file := range files {
		ext := filepath.Ext(file.Name())
		if ext != ".ips" && ext != ".crash" {
			continue
		}

		info, err := file.Info()
		if err == nil &&
			info.Mode().IsRegular() &&
			info.ModTime().After(cutoff) {
			reports = append(reports, info)
		}
	}
	slices.SortFunc(reports, func(a, b os.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	var entries []driver.DiagnosticEntry

	for _, report := range reports {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		f, err := os.Open(filepath.Join(dir, report.Name()))
		if err != nil {
			continue
		}
		summary := crashSummary(io.LimitReader(f, 128<<10), id, app)

		if err := f.Close(); err != nil {
			return nil, err
		}

		if summary != "" {
			entries = append(
				entries,
				driver.DiagnosticEntry{Level: "fatal", Text: report.ModTime().Format(time.RFC3339) + " " + summary},
			)
		}

		if len(entries) == limit {
			break
		}
	}
	slices.Reverse(entries)

	return entries, nil
}

func crashSummary(r io.Reader, id, app string) string {
	var bundle, reason string
	var matched bool
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		line := strings.TrimSpace(lines.Text())
		if strings.HasPrefix(line, "{") {
			var header struct{ BundleID string }
			if json.Unmarshal(lines.Bytes(), &header) == nil {
				bundle = header.BundleID
			}
		}
		key, value, _ := strings.Cut(line, ":")

		value = strings.TrimSpace(strings.TrimSuffix(value, ","))
		switch strings.TrimSpace(key) {
		case "Path", `"procPath"`:
			matched = strings.Contains(strings.ReplaceAll(value, `\/`, "/"), "/CoreSimulator/Devices/"+id+"/")
		case "Identifier":
			bundle = value
		case "Exception Type":
			reason = value
		case `"exception"`:
			var exception struct{ Type, Signal string }
			if json.Unmarshal([]byte(value), &exception) == nil {
				reason = cmp.Or(exception.Type, exception.Signal)
			}
		}

		if matched &&
			bundle != "" &&
			reason != "" {
			break
		}
	}

	if !matched ||
		bundle == "" ||
		(app != "" &&
			app != bundle) {
		return ""
	}

	return bundle + ": " + cmp.Or(reason, "crashed")
}
