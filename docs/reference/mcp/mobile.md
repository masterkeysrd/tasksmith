# Built-in Mobile MCP Server Reference

Complete CLI flags, tool catalog, parameters, safety annotations, and runtime limits for `tasksmith mcp serve mobile`. For setup and examples, see [Automate local simulators](../../guides/mobile-automation.md).

## Command & Manifest

List built-in MCP servers shipped in the binary:

```sh
tasksmith mcp list
```

Run the server over stdio from an MCP client or the TaskSmith daemon:

```sh
tasksmith mcp serve mobile [flags]
```

Enable via `/mcp` (**Built-in (opt-in)** → `mobile`) or a WARP manifest (`.agents/mcps/mobile.mcp.md` for workspace scope, `~/.config/tasksmith/agents/mcps/mobile.mcp.md` for global scope):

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

With `metadata.name: mobile`, tools register as `mobile__<tool>` (for example, `mobile__read_screen` and `mobile__tap`) and are deferred by default.

---

## Server Flags

Append flags after `mobile` in `spec.command`. Invalid platforms, non-positive image widths, and extra positional arguments fail startup.

| Flag | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `--headless` | boolean | `false` | Boot Android without a window and avoid opening Simulator.app on macOS. |
| `--platform` | string | `auto` | Discover available platforms (`auto`) or restrict discovery to `ios` or `android`. |
| `--device` | string | *(unset)* | Pin a simulator ID or name, AVD name, or emulator serial. |
| `--max-image-width` | integer | `1280` | Maximum screenshot width in pixels; wider images are downscaled. |
| `--adb-path` | string | *(auto-detect)* | Path to the Android SDK `adb` executable. |
| `--emulator-path` | string | *(auto-detect)* | Path to the Android SDK `emulator` executable. |
| `--enable-diagnostics` | boolean | `false` | Register `read_diagnostics` for sanitized logs and crash reports. |

---

## Default Tools (15)

Device-scoped tools default to the active device. Action results include a `[<platform> <name>] <foreground_app> — <state>` footer. Tables list true annotation hints only; `destructive` is explicitly false for every tool, including `app` and `install_app`, which can still erase data.

### Simulators

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `list_simulators` | `readOnly`, `idempotent` | List local simulators and emulators without booting them. |
| `simulator` | *(none)* | Boot, select, or shut down a simulator. |

#### `list_simulators`

Takes no parameters. Returns a JSON array with `device_id`, `platform`, `name`, `os`, `state`, and `active` for each match.

#### `simulator`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `action` | string | Yes | `boot` starts and selects the device, `select` makes it active without booting, `shutdown` stops it. |
| `device_id` | string | No | Simulator ID or emulator serial. |
| `name` | string | No | Simulator or AVD name. |
| `platform` | string | No | Restrict matches to `android` or `ios`. |

---

### Apps & URLs

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `app` | `openWorld` | List apps, inspect the foreground app, launch, terminate, or clear data. |
| `install_app` | `openWorld` | Install or uninstall an app. |
| `open_url` | `openWorld` | Open a web URL or app deep link. |

#### `app`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `action` | string | Yes | `list`, `foreground`, `launch`, `terminate`, or `clear_data`. |
| `app_id` | string | Conditional | Bundle or package ID; required for `launch`, `terminate`, and `clear_data`. |
| `relaunch` | boolean | No | Terminate before launching (default `false`). |
| `args` | array of strings | No | Launch arguments; unsupported on Android. |
| `env` | map of strings | No | Launch environment variables; unsupported on Android. |

#### `install_app`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `action` | string | Yes | `install` or `uninstall`. |
| `path` | string | Conditional | Local app file or bundle required for `install` (`.apk` on Android). |
| `app_id` | string | Conditional | Bundle or package ID required for `uninstall`. |

#### `open_url`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `url` | string | Yes | HTTP(S) URL with a host, universal link, or custom app deep link. Missing schemes, whitespace, `file:`, `javascript:`, and `data:` are rejected. |

---

### Screen Inspection & Visual Capture

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `read_screen` | `readOnly`, `idempotent` | Read the accessibility tree and refresh element refs (`[eN]`). |
| `find` | `readOnly`, `idempotent` | Find up to 20 matching elements and refresh refs. |
| `screenshot` | `readOnly`, `idempotent` | Capture the screen or one element with dimensions and scale metadata. |
| `zoom` | `readOnly`, `idempotent` | Capture a full-resolution PNG crop. |

#### `read_screen`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `filter` | string | No | `interactive`, `visible` (default behavior), or `all`. |
| `depth` | integer | No | Maximum tree depth (minimum `1`, default `15`). |
| `ref` | string | No | Root the returned subtree at this element. |

#### `find`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `query` | string | Yes | Non-blank search terms. All terms must match case-insensitively across role, label, value, hint, and identifier. |

#### `screenshot`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `ref` | string | No | Capture only this element's frame. |
| `format` | string | No | `png` (default) or `jpeg`. |

#### `zoom`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `region` | array of 4 integers | Yes | Non-negative crop bounds `[x0, y0, x1, y1]` in screenshot pixels. |

---

### Interaction & Waiting

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `tap` | `openWorld` | Tap or hold an element or logical point. |
| `swipe` | `openWorld` | Swipe by direction or between two targets. |
| `type` | `openWorld` | Insert text into a referenced or focused field. |
| `key` | `openWorld` | Press a device key. |
| `wait` | `readOnly`, `idempotent` | Pause or wait for text to appear or disappear. |

#### `tap`

Supply either `ref` or both coordinates, never both forms.

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `ref` | string | No | Tap the center of this element. |
| `x`, `y` | number | No | Non-negative logical coordinates. |
| `hold_ms` | integer | No | Long press duration in milliseconds (`0`–`10000`, default `0`). |
| `clicks` | integer | No | Consecutive taps (`1`–`3`, default `1`). |

#### `swipe`

Supply either `direction` or both endpoints. Each endpoint takes a ref or a complete coordinate pair, not both.

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `direction` | string | No | `up`, `down`, `left`, or `right`. |
| `distance` | number | No | Fraction of screen to traverse (`0.1`–`1`, default `0.6`); requires `direction`. |
| `from_ref` | string | No | Starting element. |
| `from_x`, `from_y` | number | No | Non-negative logical start coordinates. |
| `to_ref` | string | No | Ending element. |
| `to_x`, `to_y` | number | No | Non-negative logical end coordinates. |
| `duration_ms` | integer | No | Swipe duration in milliseconds (`50`–`5000`, default `300`). |

#### `type`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `text` | string | Yes | Text to insert. |
| `ref` | string | No | Focus this field first; otherwise use the focused field. |
| `clear` | boolean | No | Clear before typing (default `false`). |
| `submit` | boolean | No | Press Enter after typing (default `false`). |

#### `key`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `key` | string | Yes | `home`, `back`, `enter`, `backspace`, `tab`, `escape`, `lock`, `volume_up`, `volume_down`, or `shake` (unsupported on Android). |
| `repeat` | integer | No | Key presses (`1`–`100`, default `1`). |

#### `wait`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `text` | string | No | Case-sensitive substring that must appear in a visible label, value, or hint. |
| `text_gone` | string | No | Substring that must disappear. Both conditions must hold if both are supplied. |
| `duration_ms` | integer | No | Initial pause in milliseconds (`0`–`30000`, default `0`). |
| `timeout_ms` | integer | No | Text timeout **after** the pause (`1`–`30000` ms, default `30000`). |

---

### Device State

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `device_state` | `idempotent` | Update simulator settings. |

#### `device_state`

Supply at least one setting. Nested fields are required only when their parent object is present.

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `orientation` | string | No | `portrait` or `landscape` (Android emulator; iOS returns an instruction to rotate via `Simulator.app`). |
| `appearance` | string | No | `light` or `dark`. |
| `location` | object | No | Simulated GPS fix. |
| `location.lat` | number | Yes in `location` | Latitude in degrees (`-90`–`90`). |
| `location.lon` | number | Yes in `location` | Longitude in degrees (`-180`–`180`). |
| `location.clear` | boolean | No | Clear the fix (default `false`; unsupported on Android). |
| `permission` | object | No | Change one app permission. |
| `permission.app_id` | string | Yes in `permission` | Bundle or package ID. |
| `permission.name` | string | Yes in `permission` | Permission name. Android accepts `camera`, `location`, `notifications`, `photos`, `contacts`, and `microphone`. |
| `permission.state` | string | Yes in `permission` | `grant`, `revoke`, or `reset` (unsupported on Android). |
| `clipboard` | string | No | Replace clipboard contents. |

---

## Opt-in Tool (1)

| Tool | Required Flag | Annotations | Summary |
| :--- | :--- | :--- | :--- |
| `read_diagnostics` | `--enable-diagnostics` | `readOnly`, `idempotent` | Read sanitized device logs or crash reports, newest first. |

#### `read_diagnostics`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `device_id` | string | No | Target device ID; defaults to active. |
| `source` | string | Yes | `logs` or `crashes`. |
| `app_id` | string | No | Restrict to this app. |
| `level` | string | No | Case-insensitive log level match. |
| `filter` | string | No | Case-insensitive substring of the sanitized event text. |
| `clear` | boolean | No | Suppress previously read entries for this device, source, and app on subsequent reads (default `false`). Does not erase device logs. |
| `limit` | integer | No | Maximum events returned (`1`–`100`, default `50`). |

---

## Runtime Behavior & Limits

- **Virtual devices only:** Android discovery targets AVDs and `emulator-*` serials. iOS requires a macOS build with the CoreSimulator driver. Physical phones and tablets are never targets.
- **Lazy ownership:** Calls are serialized. The server reuses booted devices and boots on demand. Automatic shutdown on disconnect or termination stops only devices this instance booted. Explicit `simulator` shutdown can stop a reused device.
- **Refs and output:** `read_screen` and `find` replace the device's refs and cap tree output at 50,000 characters with a `[truncated]` suffix. `find` returns at most 20 matches. Refresh refs after app changes, navigation, or rotation.
- **Coordinates:** `tap` and `swipe` use logical accessibility coordinates. `zoom` takes a fresh capture and maps screenshot pixels through the last crop and scale if the device generation and dimensions still match. Otherwise it uses native pixels.
- **Password redaction:** Password values are omitted from the tree. `type` reports `typed [redacted]` for detected password fields instead of the character count.
- **Diagnostics sanitization:** The server examines the latest 100 entries before filtering. It caps each output line at 2048 bytes, strips URL credentials, queries, and fragments, and replaces sensitive entries (`authorization`, `cookie`, `bearer`, `password`, `apikey`, `api-key`, `api_key`, `token`, `secret`) with `[redacted]`.
- **Media persistence:** The harness automatically dehydrates inline `screenshot` and `zoom` images into the daemon's session `media.Store` so transcripts stay compact across turns.
