package api

import (
	"testing"
)

func TestCleanMCPErrorStripsNestedTransportWrappers(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "streamable http rejection",
			in:   `connect MCP server "github": sending "initialize": rejected by transport: 401 Unauthorized`,
			want: "401 Unauthorized",
		},
		{
			name: "calling wrapper",
			in:   `connect MCP server "github": calling "initialize": unauthorized`,
			want: "unauthorized",
		},
		{
			name: "auth sentinel and handler wrappers",
			in: `connect MCP server "github": failed to get auth handler: ` +
				`mcp authentication required: missing credential environment variable "GITHUB_TOKEN"`,
			want: `missing credential environment variable "GITHUB_TOKEN"`,
		},
		{
			name: "daemon static auth wrapper",
			in:   `MCP server "github": missing credential environment variable "GITHUB_TOKEN"`,
			want: `missing credential environment variable "GITHUB_TOKEN"`,
		},
		{
			name: "api error envelope wrapping transport error",
			in:   `api: bad_gateway (502): connect MCP server "notes": sending "initialize": connection refused`,
			want: "connection refused",
		},
		{name: "code and kind", in: "api: bad_request (invalid): failed", want: "failed"},
		{name: "code only", in: "api: not_found: failed", want: "failed"},
		{name: "no classification", in: "api: connection refused", want: "connection refused"},
		{name: "already clean", in: "connection refused", want: "connection refused"},
		{name: "empty", in: "   ", want: ""},
		{
			name: "unterminated quote is left alone",
			in:   `connect MCP server "github`,
			want: `connect MCP server "github`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CleanMCPError(tc.in); got != tc.want {
				t.Errorf("CleanMCPError(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCleanMCPErrorIsIdempotent(t *testing.T) {
	once := CleanMCPError(`connect MCP server "github": sending "initialize": rejected by transport: 401 Unauthorized`)
	if twice := CleanMCPError(once); twice != once {
		t.Errorf("second pass changed the message: %q -> %q", once, twice)
	}
}

func TestMCPSchemeUsesOAuth(t *testing.T) {
	oauth := []string{"oauth2", "client-credentials", "enterprise", " OAuth2 "}
	for _, scheme := range oauth {
		if !MCPSchemeUsesOAuth(scheme) {
			t.Errorf("MCPSchemeUsesOAuth(%q) = false, want true", scheme)
		}
	}

	static := []string{"", "bearer", "api-key", "basic"}
	for _, scheme := range static {
		if MCPSchemeUsesOAuth(scheme) {
			t.Errorf("MCPSchemeUsesOAuth(%q) = true, want false", scheme)
		}
	}
}
