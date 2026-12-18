package api

import "strings"

// MCP authentication scheme names accepted by spec.auth.type in an MCP manifest.
const (
	MCPAuthBearer            = "bearer"
	MCPAuthAPIKey            = "api-key"
	MCPAuthBasic             = "basic"
	MCPAuthOAuth2            = "oauth2"
	MCPAuthClientCredentials = "client-credentials"
	MCPAuthEnterprise        = "enterprise"
)

// MCPSchemeUsesOAuth reports whether an authentication scheme obtains its token
// from an authorization server rather than sending a credential the manifest
// already holds. Enterprise is included because it delegates to an identity
// provider even though TaskSmith cannot yet drive that handshake.
func MCPSchemeUsesOAuth(scheme string) bool {
	switch strings.ToLower(strings.TrimSpace(scheme)) {
	case MCPAuthOAuth2, MCPAuthClientCredentials, MCPAuthEnterprise:
		return true
	default:
		return false
	}
}

// mcpErrorPrefixes are redundant wrappers the MCP SDK and the daemon stack around
// the real reason a server failed, innermost first in the chain. Stripping them
// turns
// `connect MCP server "github": sending "initialize": rejected by transport: 401 Unauthorized`
// into `401 Unauthorized`.
var mcpErrorPrefixes = []string{
	"mcp authentication required: ",
	"connect MCP server ",
	"MCP server ",
	"failed to get auth handler: ",
	"failed to authorize: ",
	"rejected by transport: ",
	"calling ",
	"sending ",
}

// CleanMCPError reduces a connection failure to the reason it happened by
// stripping the nested transport wrappers the MCP SDK adds around it, so a
// listing can show `401 Unauthorized` or `missing credential environment
// variable "GITHUB_TOKEN"` instead of the whole call chain. It is idempotent: an
// already-clean message is returned unchanged.
func CleanMCPError(errText string) string {
	text := strings.TrimSpace(errText)
	if text == "" {
		return ""
	}
	for {
		next := stripOneMCPErrorPrefix(text)
		if next == text {
			return text
		}
		text = next
	}
}

// stripOneMCPErrorPrefix removes the first wrapper prefix it finds, including the
// quoted method, server name, or error text that follows it.
func stripOneMCPErrorPrefix(text string) string {
	if rest, ok := stripAPIErrorPrefix(text); ok {
		return rest
	}

	for _, prefix := range mcpErrorPrefixes {
		if !strings.HasPrefix(text, prefix) {
			continue
		}

		rest := text[len(prefix):]
		if prefix == "calling " || prefix == "sending " || prefix == "connect MCP server " || prefix == "MCP server " {
			remainder, ok := cutQuotedSuffix(rest)
			if !ok {
				continue
			}

			return remainder
		}

		return strings.TrimSpace(rest)
	}

	return text
}

func stripAPIErrorPrefix(text string) (string, bool) {
	rest, ok := strings.CutPrefix(text, "api: ")
	if !ok {
		return "", false
	}

	prefix, after, found := strings.Cut(rest, ": ")
	if found &&
		(!strings.ContainsAny(prefix, " ") || strings.HasPrefix(prefix, "status ") || strings.HasSuffix(prefix, ")")) {
		return strings.TrimSpace(after), true
	}

	return rest, true
}

// cutQuotedSuffix drops a leading quoted token and the colon that follows it,
// returning what the wrapper was wrapping. The colon is required because a
// wrapper always reads `prefix "token": reason`; without it, a real message such
// as `MCP server "notes" is not connected` would be mistaken for a wrapper.
func cutQuotedSuffix(text string) (string, bool) {
	if !strings.HasPrefix(text, "\"") {
		return "", false
	}

	end := strings.Index(text[1:], "\"")
	if end < 0 {
		return "", false
	}

	remainder := text[1+end+1:]
	if !strings.HasPrefix(remainder, ":") {
		return "", false
	}

	return strings.TrimSpace(strings.TrimPrefix(remainder, ":")), true
}

type BuiltinMCPFlag struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Destructive bool   `json:"destructive"`
}

type BuiltinMCP struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Flags       []BuiltinMCPFlag `json:"flags"`
	Installed   bool             `json:"installed"`
}

type EnableBuiltinMCPRequest struct {
	Name  string   `json:"name"`
	Scope string   `json:"scope,omitempty"`
	Flags []string `json:"flags,omitempty"`
}

// SetMCPEnabledRequest patches availability for one MCP server, following the
// same placement rules as SetToolEnabledRequest.
type SetMCPEnabledRequest struct {
	Enabled bool `json:"enabled"`
}

// MCPStatus describes the live connection state of an MCP server.
type MCPStatus string

const (
	// MCPStatusDisconnected marks a server with no active connection.
	MCPStatusDisconnected MCPStatus = "disconnected"
	// MCPStatusConnecting marks a server whose connection is in progress.
	MCPStatusConnecting MCPStatus = "connecting"
	// MCPStatusConnected marks a server that is connected and discovered.
	MCPStatusConnected MCPStatus = "connected"
	// MCPStatusAuthRequired marks a server waiting for the user to finish an
	// interactive authorization flow.
	MCPStatusAuthRequired MCPStatus = "auth_required"
	// MCPStatusError marks a server whose last connection or discovery failed.
	MCPStatusError MCPStatus = "error"
)

// MCPToolSummary describes one tool discovered on an MCP server.
type MCPToolSummary struct {
	Name         string         `json:"name"`    // "<server>__<rawName>"
	RawName      string         `json:"rawName"` // "<rawName>"
	Description  string         `json:"description,omitempty"`
	Allowed      bool           `json:"allowed"`
	Annotations  ToolAnnotation `json:"annotations"`
	InputSchema  map[string]any `json:"inputSchema,omitempty"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
}

// MCPPromptArgument describes one argument accepted by an MCP prompt.
type MCPPromptArgument struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
}

// MCPPromptSummary describes one prompt discovered on an MCP server.
type MCPPromptSummary struct {
	Name        string              `json:"name"`
	Title       string              `json:"title,omitempty"`
	Description string              `json:"description,omitempty"`
	Arguments   []MCPPromptArgument `json:"arguments,omitempty"`
	Allowed     bool                `json:"allowed"`
}

// MCPResourceSummary describes one resource discovered on an MCP server.
type MCPResourceSummary struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	URI         string `json:"uri"`
	Description string `json:"description,omitempty"`
	MIMEType    string `json:"mimeType,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Allowed     bool   `json:"allowed"`
}

// MCPServer describes a configured MCP server, its resolved transport and
// authentication configuration, its live connection state, and everything
// discovered on it. Items excluded by the server manifest's policies are still
// listed with Allowed set to false so callers can show what a server offers and
// why an item is restricted.
type MCPServer struct {
	Name        string               `json:"name"`
	DisplayName string               `json:"displayName,omitempty"`
	Description string               `json:"description,omitempty"`
	Namespace   string               `json:"namespace,omitempty"`
	Scope       string               `json:"scope,omitempty"`
	Path        string               `json:"path,omitempty"`
	Transport   string               `json:"transport"`
	Command     []string             `json:"command,omitempty"`
	Endpoint    string               `json:"endpoint,omitempty"`
	AuthType    string               `json:"authType,omitempty"`
	Status      MCPStatus            `json:"status"`
	AuthURL     string               `json:"authUrl,omitempty"`
	Error       string               `json:"error,omitempty"`
	Tools       []MCPToolSummary     `json:"tools,omitempty"`
	Prompts     []MCPPromptSummary   `json:"prompts,omitempty"`
	Resources   []MCPResourceSummary `json:"resources,omitempty"`
	// Enabled reports whether the server may connect at all: its manifest
	// declares no spec.enabled: false and WORKSPACE.md does not exclude it.
	// Disabled servers never spawn, expose zero tools/prompts/resources, and
	// stay listed so /mcp can re-enable them.
	Enabled bool `json:"enabled"`
	// DisabledBy names why a disabled server is unavailable, and therefore where
	// re-enabling it lands. Empty when Enabled.
	DisabledBy DisabledReason `json:"disabledBy,omitempty"`
}

// MCPAuthResponse reports how a user should authorize an MCP server.
type MCPAuthResponse struct {
	AuthURL string    `json:"authUrl,omitempty"`
	Status  MCPStatus `json:"status"`
}

// MCPAuthCallbackRequest carries a redirect URL the user pasted by hand so a
// waiting authorization flow can complete without the browser ever reaching the
// daemon's loopback listener.
type MCPAuthCallbackRequest struct {
	CallbackURL string `json:"callbackUrl"`
}

// MCPPromptRequest renders a prompt discovered on an MCP server. Prompts
// blocked by the server manifest's policies are rejected unless the caller is a
// user explicitly authorizing one prohibited use with AllowProhibited.
type MCPPromptRequest struct {
	Args            map[string]string `json:"args,omitempty"`
	AllowProhibited bool              `json:"allowProhibited,omitempty"`
}

// MCPPromptMessage is one rendered message of an MCP prompt.
type MCPPromptMessage struct {
	Role Role   `json:"role"`
	Text string `json:"text,omitempty"`
}

// MCPPromptResponse carries the rendered messages of an MCP prompt.
type MCPPromptResponse struct {
	Description string             `json:"description,omitempty"`
	Messages    []MCPPromptMessage `json:"messages,omitempty"`
}

// MCPResourceRequest reads one resource from an MCP server. Resources blocked by
// the server manifest's policies are rejected unless the caller is a user
// explicitly authorizing one prohibited read with AllowProhibited.
type MCPResourceRequest struct {
	URI             string `json:"uri"`
	AllowProhibited bool   `json:"allowProhibited,omitempty"`
}

// MCPResourceResponse carries the text content of a read MCP resource.
type MCPResourceResponse struct {
	URI      string `json:"uri"`
	MIMEType string `json:"mimeType,omitempty"`
	Text     string `json:"text,omitempty"`
}

// MCP policy item kinds accepted by MCPAllowPolicyRequest and named in policy
// rejection messages.
const (
	MCPAllowPolicyKindTool     = "tool"
	MCPAllowPolicyKindPrompt   = "prompt"
	MCPAllowPolicyKindResource = "resource"
)

// MCPAllowPolicyRequest names one MCP item to permit in the server's manifest.
// Kind is one of [MCPAllowPolicyKindTool], [MCPAllowPolicyKindPrompt], or
// [MCPAllowPolicyKindResource], and Value is the raw tool name, prompt name, or
// resource URI.
type MCPAllowPolicyRequest struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}
