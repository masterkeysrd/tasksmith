# Automate local simulators with the built-in mobile MCP server

Drive local Android AVD Emulators (macOS, Linux, Windows) and iOS Simulators (macOS with the iOS driver) through TaskSmith's built-in `mobile` Model Context Protocol (MCP) server—no Appium, Node.js, or external simulator wrappers required.

The server is **off by default**. Enable it for a workspace or globally to test a build, follow a deep link, or compare layouts across screen orientations.

## Before you start

Check that your `tasksmith` binary lists `mobile`:

```sh
tasksmith mcp list
```

Set up the platform tools on the machine running the TaskSmith daemon. **Simulators and emulators only:** TaskSmith never lists or controls physical phones or tablets.

### Android Emulator

Install Android SDK Platform-Tools (`adb`) and Android Emulator (`emulator`), then create an Android Virtual Device (AVD). Check the available names with:

```sh
emulator -list-avds
```

The server looks for each executable on `PATH`, then under `$ANDROID_HOME`, `$ANDROID_SDK_ROOT`, and the standard SDK location:

| Platform | SDK location |
| --- | --- |
| macOS | `~/Library/Android/sdk` |
| Linux | `~/Android/Sdk` |
| Windows | `%LOCALAPPDATA%\Android\Sdk` |

For a custom installation, pass `--adb-path <path>` and `--emulator-path <path>` with the paths to the executables, not the SDK directory.

### iOS Simulator

Use macOS with Xcode and an installed iOS Simulator runtime. Check the selected Xcode with `xcode-select -p` or set `DEVELOPER_DIR` for the server process. Check the available simulators with:

```sh
xcrun simctl list devices available
```

The iOS driver requires a pure-Go runtime bridge to CoreSimulator and SimulatorKit. Builds with only the iOS stub return no iOS devices even if `simctl` lists them. Check `list_simulators` before starting an iOS test.

## Enable the mobile server

### Option 1: Enable interactively in `/mcp`

1. Open `/mcp` in the TaskSmith TUI.
2. Select **`mobile`** under **Built-in (opt-in)** and press `Enter` or `Space`.
3. Choose a **Scope**:
   - **Workspace** writes `.agents/mcps/mobile.mcp.md`. Review and approve the fingerprint change with `/trust` before the server connects.
   - **Global** writes `~/.config/tasksmith/agents/mcps/mobile.mcp.md` and connects immediately across workspaces.
4. Optionally toggle `--headless` or `--enable-diagnostics`, then select **`Enable mobile`**.

### Option 2: Write the manifest yourself

Save `.agents/mcps/mobile.mcp.md` (workspace) or `~/.config/tasksmith/agents/mcps/mobile.mcp.md` (global):

```yaml
---
apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: mobile
  description: Control local iOS Simulators and Android Emulators.
spec:
  type: stdio
  command: [tasksmith, mcp, serve, mobile]
---
```

Keep the executable, flags, and values in one `spec.command` array. For headless Android CI, replace `spec` with:

```yaml
spec:
  type: stdio
  command: [tasksmith, mcp, serve, mobile, --platform, android, --headless]
```

To pin a test device, use the name or ID from `list_simulators`. Replace `Pixel_Test` with your AVD name:

```yaml
spec:
  type: stdio
  command: [tasksmith, mcp, serve, mobile, --device, Pixel_Test]
```

To investigate a crash, opt in to sanitized diagnostics:

```yaml
spec:
  type: stdio
  command: [tasksmith, mcp, serve, mobile, --enable-diagnostics]
```

Verify `mobile` reports `connected` in `/mcp`. Tools are deferred by default. The agent discovers names such as `mobile__list_simulators` and `mobile__read_screen` through `tool_search`.

## Drive apps effectively

### Choose a test device

Start by asking the agent to list simulators. Listing devices doesn't boot them. Use `simulator` with `action: select` to choose one, or `action: boot` to start it immediately.

Otherwise the server prefers an already-booted device and boots one only when needed. When it disconnects, it shuts down only devices it booted itself. To target another device for one call, pass its `device_id`.

### Test a build

Try a prompt like this after building a debug APK:

```text
List simulators and select the Pixel_Test AVD. Install build/debug.apk,
launch the app, and wait for the welcome screen. Find the Get started
button, tap it, and check that the sign-up form appears. Capture the
form in portrait and landscape and report any clipped labels.
```

- **Install and launch:** Give `install_app` the local build path, then call `app` with `action: launch` and the package or bundle ID. Add `relaunch: true` to terminate first. Use `action: clear_data` only when you intend to erase the app's test data.
- **Check navigation:** Use `open_url` with an app deep link or an HTTPS universal link. Verify which app opened with `app` (`action: foreground`).
- **Wait for a result:** Use `wait` with `text` for the expected label and `text_gone` for a loading message. Supply both to require both conditions instead of guessing a delay.
- **Vary the environment:** Use `device_state` to switch between dark and light mode, rotate the screen, set a GPS location, change app permissions, or replace clipboard text. Restore settings after testing a shared simulator.

### Inspect the screen before tapping

Start with `read_screen` for a compact accessibility tree. If the tree shows `[e7] button "Get started"`, pass `e7` as the `tap` ref. Use `find` to narrow a long tree to matching elements.

Each `read_screen` or `find` refreshes refs. Use only the latest set for that device. After switching apps, opening a URL, rotating, or navigating to another screen, read the screen again.

Prefer refs over coordinates. `tap` and `swipe` use **logical units** (iOS points or Android accessibility coordinates), not screenshot pixels.

For a visual check, capture the screen or an element with `screenshot`. Images wider than `--max-image-width` (default `1280` px) are downscaled. Pass `[x0, y0, x1, y1]` in **returned screenshot pixels** to `zoom` for a full-resolution crop. The harness automatically saves both images in the session's `media.Store`.

## Opt-in diagnostics and safety boundaries

- **Outside the `bash` sandbox:** The daemon runs `tasksmith mcp serve mobile` as a local stdio child process. Review workspace manifests with `/trust`. Use a dedicated test device: disconnecting doesn't undo app or setting changes.
- **Virtual devices only:** Android targets AVDs and emulator serials; iOS targets CoreSimulator devices. Connecting a physical phone won't make it available.
- **Password redaction:** For a detected password field, `type` returns `typed [redacted]` instead of a character count. Use test credentials and avoid capturing sensitive screens.
- **Diagnostics are off by default:** `--enable-diagnostics` exposes `read_diagnostics` for sanitized `logs` and `crashes`. Filter by `app_id` when possible and remove the flag after debugging.

## Next steps

- [Look up every mobile tool, parameter, flag, and annotation](../reference/mcp/mobile.md).
- [Configure MCP policies, filters, and other servers](./tools-and-mcp.md).
- [Review the WARP MCP manifest schema](../reference/manifests/mcp.md).
- [Manage workspace trust for executable manifests](./trust.md).
