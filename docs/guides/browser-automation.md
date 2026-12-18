# Automate a local browser with the built-in MCP server

Give TaskSmith agents direct control over local Chrome, Chromium, Brave, or Edge through the built-in `browser` Model Context Protocol (MCP) server—no Node.js, Playwright, or browser extensions required.

The server ships inside the `tasksmith` binary and is **off by default**. Enable it per workspace or globally when you want an agent to test web apps, verify layouts, inspect accessibility trees, or debug frontend state.

## Before you start

Install a Chromium-family browser on the machine running the TaskSmith daemon. The server discovers the first available executable automatically:

| Platform | Auto-discovered browsers |
| --- | --- |
| macOS | `/Applications/` bundles for Google Chrome, Chromium, Brave Browser, Microsoft Edge, then `PATH` |
| Linux | `google-chrome`, `google-chrome-stable`, `chromium`, `chromium-browser`, `microsoft-edge`, `brave-browser` on `PATH` |
| Windows | Chrome, Edge, and Chromium under `ProgramFiles`, `ProgramFiles(x86)`, `LocalAppData`, then `PATH` |

If your browser lives in a custom location, pass `--chrome-path <path>`. To control an already running browser instead of launching a fresh one, pass `--cdp-url <url>`.

Confirm the built-in server is available in your binary:

```sh
tasksmith mcp list
```

## Enable the browser server

### Option 1: Enable interactively in `/mcp`

1. Open `/mcp` in the TaskSmith TUI.
2. Select **`browser`** under **Built-in (opt-in)** and press `Enter` or `Space`.
3. Choose a **Scope**:
   - **Workspace** writes `.agents/mcps/browser.mcp.md`. Because this adds an executable resource to the repository, review and approve the fingerprint change with `/trust` before the server connects.
   - **Global** writes `~/.config/tasksmith/agents/mcps/browser.mcp.md` and connects immediately across all workspaces.
4. Optionally toggle flags (`--headless`, `--enable-diagnostics`, `--enable-eval`, `--enable-uploads`), then select **`Enable browser`**.

### Option 2: Write the manifest yourself

Save `.agents/mcps/browser.mcp.md` (workspace) or `~/.config/tasksmith/agents/mcps/browser.mcp.md` (global):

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

In WARP manifests, combine the executable and all flags into a single `spec.command` array. For headless testing with sanitized console and network logs enabled:

```yaml
spec:
  type: stdio
  command:
    - tasksmith
    - mcp
    - serve
    - browser
    - --headless
    - --enable-diagnostics
```

Open `/mcp` and verify `browser` reports `connected`. Tools are deferred by default and registered under canonical names such as `browser__navigate`, `browser__read_page`, and `browser__screenshot`—the agent discovers them via `tool_search` when you ask it to inspect or test a page.

## Drive pages effectively

The server launches Chromium lazily on the first tool call (using an ephemeral temporary profile) and closes it cleanly when the MCP server disconnects.

- **Start with the accessibility tree, not screenshots:** `read_page` returns a compressed, token-efficient accessibility tree where interactive and visible nodes carry short element refs (`[e1]`, `[e2]`, …). Use `find` to search by role, label, or value when a page is large, or `get_page_text` for clean main-body prose.
- **Refresh refs after navigation:** Element refs belong to the current page generation. Calling `navigate` invalidates old refs; call `read_page` or `find` again on the new page to obtain fresh refs.
- **Combine screenshots with `zoom`:** `screenshot` captures the viewport, a full page, or a single ref and downscales images wider than `--max-image-width` (default `1280` px) to preserve model context. When fine text or dense charts need closer inspection, pass a `[x0, y0, x1, y1]` region in screenshot pixels to `zoom` for a full-resolution crop.
- **Drive forms and async UI:** Use `click`, `hover`, `drag`, `type`, `form_input`, `key`, and `scroll` with element refs or CSS coordinates, and synchronize on `wait` (`text`, `text_gone`, or `duration_ms`) instead of blind polling.
- **Work across tabs:** Use `list_tabs` and `tab` (`new`, `switch`, `close`) or target a specific tab by passing `tab_id` on any page tool.

## Attach to an existing browser session (`--cdp-url`)

To reuse an authenticated browser session or watch the agent work inside an existing Chrome instance, start Chrome with remote debugging enabled on loopback:

```sh
google-chrome --remote-debugging-port=9222 --user-data-dir=/tmp/chrome-debug
```

Then point the manifest at the HTTP or WebSocket CDP endpoint:

```yaml
spec:
  type: stdio
  command:
    - tasksmith
    - mcp
    - serve
    - browser
    - --cdp-url
    - http://127.0.0.1:9222
```

When `--cdp-url` is set, the server connects to the remote target instead of spawning Chrome and leaves that browser running when TaskSmith exits.

To keep cookies and local storage across runs while still letting TaskSmith manage the browser process, pass `--user-data-dir <dir>` instead of `--cdp-url`.

## Opt-in capabilities and safety boundaries

Treat the browser server as a privileged local tool:

- **Runs outside the `bash` sandbox:** Like other local `stdio` MCP servers, `tasksmith mcp serve browser` runs as a daemon-managed child process connecting directly to Chromium over CDP. Workspace manifests are trust-fingerprinted and require `/trust`.
- **Restricted URL schemes:** `navigate` and `tab` only allow `http://`, `https://`, and `about:blank` (bare hostnames default to `https://`). Local `file://`, `chrome://`, and `javascript:` URLs are rejected.
- **Ephemeral profile by default:** Unless you configure `--user-data-dir` or `--cdp-url`, Chromium starts with a fresh temporary directory that is deleted on exit and never touches your personal browser profile.
- **Password redaction:** `type` detects password fields and returns `typed [redacted]` instead of echoing secret text or character counts.
- **Opt-in flags stay disabled unless explicitly added:**

| Flag | Tool exposed | Safety notes |
| --- | --- | --- |
| `--enable-diagnostics` | `read_diagnostics` | Reads up to 200 recent console or network events per tab. URLs strip query strings/fragments, entries cap at 2048 bytes, and sensitive keys (`authorization`, `cookie`, `bearer`, `password`, `api_key`, `token`, `secret`) are redacted. |
| `--enable-eval` | `eval` | Marked **destructive**. Executes arbitrary JavaScript in the page context; enable only for trusted targets. |
| `--enable-uploads` | `upload_file` | Marked **destructive**. Attaches local regular files from disk to `<input type="file">` elements. |

You can narrow exposed tools further with `spec.policies.tools` in the MCP manifest (for example, `exclude: ["tab", "drag"]` or `include: ["navigate", "read_page", "screenshot", "zoom"]` for a read-only visual audit). Every call still flows through TaskSmith's [permission pipeline](./permissions.md) using the server's tool annotations.

## Next steps

- [Look up every browser tool, parameter, flag, and annotation](../reference/mcp/browser.md).
- [Configure MCP policies, filters, and other servers](./tools-and-mcp.md).
- [Review the WARP MCP manifest schema](../reference/manifests/mcp.md).
- [Manage workspace trust for executable manifests](./trust.md).
