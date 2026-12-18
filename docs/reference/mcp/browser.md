# Built-in Browser MCP Server Reference

Complete CLI flags, tool catalog, parameters, safety annotations, and runtime limits for `tasksmith mcp serve browser`. For setup walkthroughs and workflow advice, see [Automate a local browser](../../guides/browser-automation.md).

## Command & Manifest

List built-in MCP servers shipped in the binary:

```sh
tasksmith mcp list
```

Run the server over stdio (intended to be spawned by an MCP client or the TaskSmith daemon):

```sh
tasksmith mcp serve browser [flags]
```

Enable in TaskSmith via `/mcp` (**Built-in (opt-in)** → `browser`) or with a WARP manifest (`.agents/mcps/browser.mcp.md` for workspace scope, `~/.config/tasksmith/agents/mcps/browser.mcp.md` for global scope):

```yaml
---
apiVersion: warp/v1alpha1
kind: MCP
metadata:
  name: browser
  description: Control Chrome, Chromium, Brave or Edge over CDP.
spec:
  type: stdio
  command: [tasksmith, mcp, serve, browser]
---
```

When enabled under `metadata.name: browser`, tools register in TaskSmith as `browser__<tool>` (for example, `browser__navigate`, `browser__read_page`) and are deferred by default.

---

## Server Flags

Append flags after `browser` in `spec.command`. Invalid or non-positive `--viewport` or `--max-image-width` values fail startup.

| Flag | Type | Default | Description |
| :--- | :--- | :--- | :--- |
| `--headless` | boolean | `false` | Launch Chromium with `--headless=new` (no visible window). |
| `--cdp-url` | string | *(unset)* | Attach to an existing `http(s)` CDP base/version URL (queries `/json/version`) or `ws(s)` debugger URL instead of launching a browser. |
| `--user-data-dir` | string | *(ephemeral temp dir)* | Chrome profile directory. When omitted, a temporary profile is created and deleted on shutdown. |
| `--chrome-path` | string | *(auto-detect)* | Explicit path to a Chrome, Chromium, Brave, or Edge executable. |
| `--viewport` | string (`WxH`) | `1280x800` | Initial window/CSS viewport size in positive pixels. |
| `--max-image-width` | integer | `1280` | Maximum output width in pixels for `screenshot`; wider images are downscaled proportionally. |
| `--enable-diagnostics` | boolean | `false` | Register the opt-in `read_diagnostics` tool. |
| `--enable-eval` | boolean | `false` | Register the opt-in `eval` tool (marked destructive). |
| `--enable-uploads` | boolean | `false` | Register the opt-in `upload_file` tool (marked destructive). |

---

## Default Tools (16)

Every page-scoped tool accepts an optional `tab_id` string; omitting it targets the active tab. Action tools append a `[tab <id>] <title> — <url>` footer to their text result.

### Navigation & Tabs

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `navigate` | `idempotent`, `openWorld` | Navigate the tab (`goto`, `back`, `forward`, `reload`) and wait for readiness. |
| `list_tabs` | `readOnly`, `idempotent` | List open page tabs and indicate the active tab. |
| `tab` | `openWorld` | Create (`new`), switch to (`switch`), or close (`close`) a page tab. |

#### `navigate`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `url` | string | No | Destination for `goto`; bare hostnames default to `https://`. Only `http://`, `https://`, and `about:blank` are allowed. |
| `action` | string | No | One of `goto` (default), `back`, `forward`, `reload`. |
| `wait_until` | string | No | Page readiness event: `load` (default), `domcontentloaded`, or `networkidle`. |
| `timeout_ms` | integer | No | Navigation timeout in milliseconds (`1`–`30000`, default `30000`). |

#### `list_tabs`

Takes no parameters.

#### `tab`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `action` | string | Yes | Operation to perform: `new`, `switch`, or `close`. |
| `tab_id` | string | No | Tab to switch to or close; required for `switch`. |
| `url` | string | No | Initial URL for `new`; defaults to `about:blank`. |

---

### Page Inspection & Visual Capture

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `read_page` | `readOnly`, `idempotent` | Read the compressed accessibility tree and refresh element refs (`[eN]`). |
| `get_page_text` | `readOnly`, `idempotent` | Extract visible main text content from the page. |
| `find` | `readOnly`, `idempotent` | Search accessible elements by role, name, description, or value (up to 20 matches) and refresh refs. |
| `screenshot` | `readOnly`, `idempotent` | Capture a viewport, full-page, or single-element PNG/JPEG image. |
| `zoom` | `readOnly`, `idempotent` | Crop a full-resolution PNG region using `[x0, y0, x1, y1]` pixel coordinates from the last screenshot. |

#### `read_page`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `filter` | string | No | Elements to include: `interactive`, `visible`, or `all`. |
| `depth` | integer | No | Maximum tree depth (minimum `1`, default `15`). |
| `ref` | string | No | Element ref at which to root the returned subtree. |

#### `get_page_text`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |

#### `find`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `query` | string | Yes | Non-blank search terms matched case-insensitively against element role, name, description, and value. |

#### `screenshot`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `ref` | string | No | Capture only the referenced element's bounding box. |
| `format` | string | No | Image encoding: `png` (default) or `jpeg`. |
| `full_page` | boolean | No | Capture the entire scrollable page instead of the viewport. |

Returns a metadata line (`<w>x<h> native=<nw>x<nh> scale=<scale> <url>`) alongside the image content block. Images wider than `--max-image-width` are downscaled; `scale` records the ratio used by `zoom`.

#### `zoom`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `region` | array of 4 integers | Yes | Crop bounds `[x0, y0, x1, y1]` (`>= 0`) in the pixel coordinate space of the most recent `screenshot` on that document. |

---

### Interaction & Waiting

| Tool | Annotations | Summary |
| :--- | :--- | :--- |
| `click` | `openWorld` | Click an element ref or CSS pixel coordinates. |
| `hover` | `idempotent` | Move the pointer over an element ref or CSS coordinates. |
| `drag` | `openWorld` | Drag between element refs or CSS coordinates. |
| `type` | `openWorld` | Insert text into a referenced field or the currently focused element. |
| `form_input` | `idempotent`, `openWorld` | Set the value or checked/selected state of a form control. |
| `key` | `openWorld` | Dispatch a key press or modifier chord (for example, `Enter`, `Ctrl+a`). |
| `scroll` | *(none)* | Scroll in a direction or scroll a referenced element into view. |
| `wait` | `readOnly`, `idempotent` | Pause for a duration and/or wait for text to appear or disappear. |

#### `click`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `ref` | string | No | Element ref to click (supply `ref` or both `x` and `y`). |
| `x`, `y` | number | No | Coordinates in CSS pixels when `ref` is omitted. |
| `button` | string | No | Mouse button: `left` (default), `right`, or `middle`. |
| `clicks` | integer | No | Consecutive click count (`1`–`3`, default `1`). |
| `modifiers` | array of strings | No | Held modifiers (`alt`/`option`, `ctrl`/`control`, `meta`/`cmd`/`command`, `shift`). |

#### `hover`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `ref` | string | No | Element ref to hover over (supply `ref` or both `x` and `y`). |
| `x`, `y` | number | No | Coordinates in CSS pixels when `ref` is omitted. |

#### `drag`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `from_ref` | string | No | Starting element ref (supply `from_ref` or both `from_x` and `from_y`). |
| `from_x`, `from_y` | number | No | Starting CSS coordinates. |
| `to_ref` | string | No | Ending element ref (supply `to_ref` or both `to_x` and `to_y`). |
| `to_x`, `to_y` | number | No | Ending CSS coordinates. |
| `modifiers` | array of strings | No | Held modifier keys during the drag. |

#### `type`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `text` | string | Yes | Text to insert. |
| `ref` | string | No | Element ref to focus before typing. |
| `clear` | boolean | No | Select all and clear the field before typing. |
| `submit` | boolean | No | Press `Enter` after typing. |

Typing into a password field returns `typed [redacted]`.

#### `form_input`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `ref` | string | Yes | Form control ref to update. |
| `value` | string \| boolean \| number \| string[] | Yes | Text, checked state, numeric value, or list of selected option values. |

#### `key`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `key` | string | Yes | Key name or chord such as `Enter`, `Tab`, `Escape`, `ArrowDown`, or `Ctrl+a`. |
| `repeat` | integer | No | Number of key presses (`1`–`100`, default `1`). |
| `hold_ms` | integer | No | Milliseconds to hold each key press (`0`–`30000`). |

#### `scroll`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `direction` | string | No | Scroll direction: `up`, `down` (default), `left`, or `right`. |
| `amount` | integer | No | Number of 100-pixel wheel steps (`1`–`20`, default `1`). |
| `ref` | string | No | Element ref to scroll over or reveal. |
| `x`, `y` | number | No | Wheel position in CSS pixels. |
| `into_view` | boolean | No | Scroll the referenced element into view instead of dispatching a wheel scroll. |

#### `wait`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `text` | string | No | Substring that must appear in `document.body.innerText`. |
| `text_gone` | string | No | Substring that must disappear from `document.body.innerText`. |
| `duration_ms` | integer | No | Milliseconds to pause before checking text (`0`–`30000`). |
| `timeout_ms` | integer | No | Maximum wait including the pause (`1`–`30000`; defaults to `30000` when waiting on text). |

---

## Opt-in Tools (3)

These tools are omitted from the MCP server unless their corresponding startup flag is passed.

| Tool | Required Flag | Annotations | Summary |
| :--- | :--- | :--- | :--- |
| `read_diagnostics` | `--enable-diagnostics` | `readOnly`, `idempotent` | Read recent sanitized console or network events for a tab. |
| `eval` | `--enable-eval` | `destructive`, `openWorld` | Evaluate a JavaScript expression in the page context. |
| `upload_file` | `--enable-uploads` | `destructive`, `openWorld` | Attach one or more local regular files to a file input. |

#### `read_diagnostics`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `source` | string | Yes | Event ring to read: `console` or `network`. |
| `level` | string | No | Filter entries to one log level (for example, `error`, `warning`, `log`). |
| `filter` | string | No | Case-insensitive substring filter. |
| `clear` | boolean | No | Clear the selected log ring after reading. |
| `limit` | integer | No | Maximum events to return (`1`–`100`, default `50`). |

#### `eval`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `expression` | string | Yes | JavaScript expression to evaluate in page context. |
| `timeout_ms` | integer | No | Evaluation timeout in milliseconds (`1`–`30000`, default `30000`). |

#### `upload_file`

| Parameter | Type | Required | Description |
| :--- | :--- | :--- | :--- |
| `tab_id` | string | No | Target tab ID; defaults to the active tab. |
| `ref` | string | Yes | File input element ref. |
| `paths` | array of strings | Yes | At least one path to an existing regular file on disk. |

---

## Runtime Behavior & Limits

- **Lazy connection:** Chromium is launched (or `--cdp-url` is dialed) on the first tool call with a 15-second startup timeout. Calls are serialized per server instance.
- **Clean shutdown:** When TaskSmith spawned Chromium, `Browser.close` is sent on exit (falling back to process kill after 2 seconds) and ephemeral `--user-data-dir` directories are removed. Attached `--cdp-url` browsers are left running.
- **Text output cap:** `read_page` and `get_page_text` truncate responses at 50,000 characters with a `[truncated]` suffix.
- **Diagnostics sanitization:** Console and network logs keep a 200-entry ring buffer per tab, cap each entry at 2048 bytes, strip URLs to `scheme://host/path`, and replace entries matching sensitive token keywords (`authorization`, `cookie`, `bearer`, `password`, `api_key`, `token`, `secret`) with `[redacted]`.
- **Media persistence:** Inline `screenshot` and `zoom` images returned over MCP are dehydrated automatically into the daemon's session media store by the harness so transcripts stay compact across turns.
