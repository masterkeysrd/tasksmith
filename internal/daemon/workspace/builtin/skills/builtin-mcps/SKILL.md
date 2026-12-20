---
apiVersion: warp/v1alpha1
kind: Skill
metadata:
  name: builtin-mcps
  displayName: Built-in MCP Servers (Browser, Computer & Mobile)
  description: Enable and drive TaskSmith's built-in zero-dependency MCP servers—browser (Chrome/Chromium/Edge over CDP), computer (host desktop via osdrive), and mobile (iOS Simulator & Android Emulator)—with no Playwright, idb, Appium, or Maestro required.
spec:
  useWhen: "The user asks to test, inspect, verify, or automate a web app in a browser, a desktop app/window, or a mobile app in an iOS Simulator or Android Emulator, or asks to enable TaskSmith's built-in browser, computer, or mobile MCP servers—load first whenever browser__*, computer__*, or mobile__* tools are not active yet."
  keywords: [browser, chrome, chromium, cdp, web ui, computer, desktop, screenshot, accessibility, osdrive, mobile, ios simulator, android emulator, simulator, emulator, simctl, adb, builtin mcp, tasksmith mcp]
---

# Built-in MCP Servers (`browser`, `computer` & `mobile`)

TaskSmith bundles opt-in stdio MCP servers directly inside the `tasksmith` binary (`tasksmith mcp list`). They are **off by default**, require **no external automation frameworks or drivers**, and run outside the `bash` sandbox.

## Enabling a built-in server

**New MCP tools enter your session on the next turn after the daemon connects.** Drive browsers exclusively through `browser__*` and simulators/emulators exclusively through `mobile__*`.

Check whether those tools are already active (`tool_search` or active tools). When they are missing, **completing the hand-off below is the success condition for this turn**—leave builds, bundlers, and simulators untouched so the next turn starts cleanly once the server connects:

1. **Default — interactive `/mcp` (required for Global scope):** `~/.config/tasksmith/` is write-protected from agent tools, so **Global** setup (`~/.config/tasksmith/agents/mcps/<name>.mcp.md`) is always done through `/mcp`. Tell the user TaskSmith's built-in `browser` or `mobile` server provides the full interactive loop out of the box, and ask them to run `/mcp` → **Built-in (opt-in)** → select the server → **Global** (writes, reloads, and connects immediately) or **Workspace** (requires `/trust`), then reply to continue.
2. **Writing the manifest directly (only when the user asks you to write it):**
   - Ask the user **where to place the manifest** before writing any file:
     - **Workspace root:** `<workspace-root>/.agents/mcps/<name>.mcp.md` (shared across the workspace, requires `/trust`).
     - **Project / subproject** (in a multi-project workspace): `<project>/.agents/mcps/<name>.mcp.md` (scoped to that subproject, requires `/trust`).
     - **Global (user-wide):** enabled via `/mcp` → **Built-in (opt-in)** → **Global**, since `~/.config/tasksmith/` is write-protected from agent tools.
   - Once the user chooses a workspace or project path, copy the manifest block below verbatim, adding only flags the user asked for.
   - Finish your turn by asking the user to run `/workspace reload` (or `R` in `/mcp`) and `/trust`, then reply once connected so the tools load on the next turn.

---

## `browser` (`tasksmith mcp serve browser` → `browser__*`)

Controls local Chrome, Chromium, Brave, or Edge directly over Chrome DevTools Protocol (CDP) — **no Node.js, Playwright, or browser extensions required**.

- **16 default tools:** `navigate`, `list_tabs`, `tab`, `read_page` (compressed accessibility tree with `[eN]` refs), `get_page_text`, `find`, `screenshot` (downscaled), `zoom` (full-resolution crop), `click`, `hover`, `drag`, `type` (password-redacted), `form_input`, `key`, `scroll`, `wait`.
- **Flags** (append as separate `spec.command` items after `browser`): `--headless`, `--chrome-path <path>`, `--user-data-dir <dir>` (ephemeral by default; prefer fresh profile), `--cdp-url <url>` (trusted endpoint only), `--viewport <WxH>` (default `1280x800`), `--max-image-width <px>` (default `1280`).
- **Opt-in flags (leave off unless explicitly requested):** `--enable-diagnostics` (`read_diagnostics`), `--enable-eval` (`eval`, destructive), `--enable-uploads` (`upload_file`, destructive).

```yaml
---
apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: browser
  description: Control a local browser over CDP.
spec:
  type: stdio
  command: [tasksmith, mcp, serve, browser]
---
```

---

## `mobile` (`tasksmith mcp serve mobile` → `mobile__*`)

Controls local **iOS Simulators** (macOS) and **Android AVD Emulators** (macOS/Linux/Windows). Strictly **simulators and emulators only** — physical USB/Wi-Fi devices are ignored by design.

**Zero external automation drivers required:** tap, swipe, typing, hardware keys, and accessibility-tree inspection are built directly into `tasksmith` — **no `idb`, `idb_companion`, Appium, Maestro, or Node.js required**. Only requires Xcode (macOS) for iOS Simulators or Android SDK (`adb` + `emulator`) for Android Emulators.

- **15 default tools:** `list_simulators`, `simulator` (`boot`/`shutdown`/`select`), `app` (`list`/`foreground`/`launch`/`terminate`/`clear_data`), `install_app` (`install`/`uninstall` `.app`/`.apk`), `open_url` (HTTP/HTTPS, universal links, custom deep links), `read_screen` (compressed accessibility/view tree with `[eN]` refs), `find`, `screenshot` (downscaled), `zoom` (full-resolution crop in screenshot pixels), `tap` (refs or logical points, multi-tap, long-press), `swipe`, `type` (clear/submit, password-redacted), `key` (`home`, `back`, `enter`, `backspace`, `tab`, `escape`, `lock`, `volume_up`, `volume_down`, `shake`), `wait` (`text`, `text_gone`, `duration_ms`), `device_state` (appearance `light`/`dark`, orientation on Android, GPS location, app permissions, clipboard).
- **Flags** (append as separate `spec.command` items after `mobile`): `--headless`, `--platform <auto|ios|android>` (default `auto`), `--device <id-or-name>`, `--adb-path <path>`, `--emulator-path <path>`, `--max-image-width <px>` (default `1280`).
- **Opt-in flag (leave off unless explicitly requested):** `--enable-diagnostics` (`read_diagnostics` for sanitized device logs and crash reports).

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

---

## `computer` (`tasksmith mcp serve computer` → `computer__*`)

Observes and controls the host desktop via `kite/x/osdrive` (CGO-free on macOS, Windows, and Linux X11; Wayland is unsupported). Screenshots run in a short-lived self-exec helper (`tasksmith mcp capture`) serialized by a cross-process lock to avoid macOS single-capturer stalls.

- **13 tools:** `status`, `list_windows`, `read_window` (macOS accessibility tree with `[eN]` refs; returns `ErrUnsupported` on Windows/X11), `screenshot` (downscaled PNG/JPEG with bounds/scale metadata), `zoom` (native-resolution crop in image-space), `focus_window`, `click`, `move`, `drag`, `type`, `key`, `scroll`, `wait`.
- **Flags** (append as separate `spec.command` items after `computer`): `--display <id>` (default primary), `--max-width <px>` (default `1280`).
- **Safety:** acquires a single-session host lock before the first mutating action, guards every input event with the target PID (`ProcessGuard`), and marks input tools destructive/open-world.

```yaml
---
apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: computer
  description: Observe and control the host desktop.
spec:
  type: stdio
  command: [tasksmith, mcp, serve, computer]
---
```
