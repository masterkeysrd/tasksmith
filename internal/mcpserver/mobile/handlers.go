package mobile

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/masterkeysrd/tasksmith/internal/mcpserver/mobile/driver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type device struct {
	driver.Simulator
	driver     driver.Driver
	attached   bool
	generation uint64
	refs       map[string]reference
	foreground string
	shot       screenshot
	cleared    map[logKey][]driver.DiagnosticEntry
}

func textResult(text string, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		return nil, err
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: text},
		},
	}, nil
}

func (d *device) invalidate() {
	d.generation++
	d.refs = make(map[string]reference)
}

func (d *device) currentApp(ctx context.Context) (string, error) {
	app, err := d.driver.ForegroundApp(ctx, d.ID)
	if err != nil {
		return "", err
	}

	if app != d.foreground {
		d.invalidate()
	}
	d.foreground = app

	return app, nil
}

func (d *device) actionResult(ctx context.Context, text string, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		return nil, err
	}

	app := "-"
	if d.State == "booted" {
		app, err = d.currentApp(ctx)
		if err != nil {
			return nil, err
		}
	}

	return textResult(fmt.Sprintf("%s\n[%s %s] %s — %s", text, d.Platform, d.Name, cmp.Or(app, "-"), d.State), nil)
}

func (m *mobile) inventory(ctx context.Context, platform string) ([]*device, error) {
	var devices []*device

	for _, backend := range m.drivers {
		if (m.platform != "auto" && backend.Platform() != m.platform) ||
			(platform != "" && backend.Platform() != platform) {
			continue
		}

		sims, err := backend.ListSimulators(ctx)
		if err != nil {
			return nil, err
		}

		for _, sim := range sims {
			if !driver.Matches(sim, m.device) {
				continue
			}

			d := m.devices[sim.ID]
			if d == nil ||
				d.Name != sim.Name ||
				d.State != sim.State {
				d = &device{Simulator: sim, driver: backend}
				m.devices[sim.ID] = d
				delete(m.owned, sim.ID)
			}
			devices = append(devices, d)
		}
	}

	return devices, nil
}

func (m *mobile) handleListSimulators(ctx context.Context, _ listSimulatorsInput) (*mcp.CallToolResult, error) {
	devices, err := m.inventory(ctx, "")
	if err != nil {
		return nil, err
	}

	type entry struct {
		driver.Simulator
		Active bool `json:"active"`
	}

	entries := make([]entry, 0, len(devices))
	for _, d := range devices {
		entries = append(entries, entry{Simulator: d.Simulator, Active: m.active == d.ID})
	}

	data, err := json.Marshal(entries)

	return textResult(string(data), err)
}

func (m *mobile) selectDevice(ctx context.Context, in simulatorInput) (*device, error) {
	devices, err := m.inventory(ctx, in.Platform)
	if err != nil {
		return nil, err
	}

	var selected *device

	for _, d := range devices {
		if !driver.Matches(d.Simulator, in.DeviceID) ||
			(in.Name != "" &&
				d.Name != in.Name) {
			continue
		}

		if d.ID == m.active || d.ID == in.DeviceID {
			selected = d
			break
		}

		if selected == nil ||
			(selected.State != "booted" &&
				d.State == "booted") {
			selected = d
		}
	}

	if selected == nil {
		return nil, errors.New("no matching simulator; call list_simulators")
	}

	return selected, nil
}

func (m *mobile) boot(ctx context.Context, d *device) (*device, error) {
	wasBooted := d.State == "booted"
	if wasBooted && (m.headless || d.attached) {
		return d, nil
	}

	sim, err := d.driver.Boot(ctx, d.ID, m.headless)
	if err != nil {
		return nil, err
	}

	delete(m.devices, d.ID)

	if m.active == d.ID {
		m.active = sim.ID
	}
	d.Simulator = sim
	d.attached = true

	if !wasBooted {
		d.invalidate()
	}

	m.devices[sim.ID] = d
	if !wasBooted && !sim.Reused {
		m.owned[sim.ID] = d
	}

	return d, nil
}

func (m *mobile) target(ctx context.Context, id string) (*device, error) {
	d, err := m.selectDevice(ctx, simulatorInput{DeviceID: id})
	if err != nil {
		return nil, err
	}

	d, err = m.boot(ctx, d)
	if err != nil {
		return nil, err
	}

	if id == "" || m.active == "" {
		m.active = d.ID
	}

	return d, nil
}

func (m *mobile) handleSimulator(ctx context.Context, in simulatorInput) (*mcp.CallToolResult, error) {
	d, err := m.selectDevice(ctx, in)
	if err != nil {
		return nil, err
	}

	switch in.Action {
	case "shutdown":
		if d.State == "booted" {
			if err := d.driver.Shutdown(ctx, d.ID); err != nil {
				return nil, err
			}
			delete(m.owned, d.ID)
			d.State = "shutdown"
		}

		if m.active == d.ID {
			m.active = ""
		}
	case "boot":
		d, err = m.boot(ctx, d)
		if err != nil {
			return nil, err
		}
		m.active = d.ID
	case "select":
		m.active = d.ID
	}
	d.invalidate()

	return d.actionResult(ctx, in.Action+" "+d.ID, nil)
}

func (m *mobile) handleApp(ctx context.Context, in appInput) (*mcp.CallToolResult, error) {
	if in.Action != "list" &&
		in.Action != "foreground" &&
		strings.TrimSpace(in.AppID) == "" {
		return nil, errors.New("app_id is required")
	}

	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	switch in.Action {
	case "list":
		apps, err := d.driver.ListApps(ctx, d.ID)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(apps)

		return d.actionResult(ctx, string(data), err)
	case "foreground":
		return d.actionResult(ctx, "foreground", nil)
	case "launch":
		err = d.driver.LaunchApp(ctx, d.ID, in.AppID, driver.LaunchOptions{
			Relaunch: in.Relaunch,
			Args:     in.Args,
			Env:      in.Env,
		})
	case "terminate":
		err = d.driver.TerminateApp(ctx, d.ID, in.AppID)
	case "clear_data":
		err = d.driver.ClearAppData(ctx, d.ID, in.AppID)
	}
	d.invalidate()

	return d.actionResult(ctx, in.Action+" "+in.AppID, err)
}

func (m *mobile) handleInstallApp(ctx context.Context, in installAppInput) (*mcp.CallToolResult, error) {
	if in.Action == "install" && strings.TrimSpace(in.Path) == "" {
		return nil, errors.New("path is required")
	}

	if in.Action == "uninstall" && strings.TrimSpace(in.AppID) == "" {
		return nil, errors.New("app_id is required")
	}

	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	if in.Action == "install" {
		err = d.driver.InstallApp(ctx, d.ID, in.Path)
	} else {
		err = d.driver.UninstallApp(ctx, d.ID, in.AppID)
	}
	d.invalidate()

	return d.actionResult(ctx, in.Action+" complete", err)
}

func (m *mobile) handleOpenURL(ctx context.Context, in openURLInput) (*mcp.CallToolResult, error) {
	u, err := url.Parse(in.URL)
	if err != nil || strings.ContainsAny(in.URL, " \t\r\n") {
		return nil, errors.New("invalid URL")
	}

	switch u.Scheme {
	case "", "file", "javascript", "data":
		return nil, errors.New("expected a web URL or app deep link")
	case "http", "https":
		if u.Hostname() == "" {
			return nil, errors.New("missing URL host")
		}
	}

	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}
	d.invalidate()

	return d.actionResult(ctx, "opened "+in.URL, d.driver.OpenURL(ctx, d.ID, in.URL))
}

func (m *mobile) handleDeviceState(ctx context.Context, in deviceStateInput) (*mcp.CallToolResult, error) {
	if in.DeviceStatePatch == (driver.DeviceStatePatch{}) {
		return nil, errors.New("specify a device setting")
	}

	d, err := m.target(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}

	text, err := d.driver.SetDeviceState(ctx, d.ID, in.DeviceStatePatch)
	if in.Orientation != "" {
		d.invalidate()
	}

	return d.actionResult(ctx, text, err)
}
