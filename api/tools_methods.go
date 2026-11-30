package api

import (
	"fmt"
	"strings"
)

// TextContent returns the rendered instructions for the loaded skill to provide to the LLM.
func (o LoadSkillOutput) TextContent() string {
	if o.Path != "" {
		return fmt.Sprintf("Base directory: %s\n\n%s", o.Path, o.Instructions)
	}

	return o.Instructions
}

// TextContent returns the rendered instructions for the loaded rule to provide to the LLM.
func (o LoadRuleOutput) TextContent() string {
	if o.Path != "" {
		return fmt.Sprintf("Rule path: %s\n\n%s", o.Path, o.Instructions)
	}

	return o.Instructions
}

// TextContent renders web search results as a numbered list so the model reads
// titles, URLs, and snippets instead of a raw JSON blob.
func (o WebSearchOutput) TextContent() string {
	if len(o.Results) == 0 {
		return "No search results found."
	}

	var sb strings.Builder
	for i, res := range o.Results {
		fmt.Fprintf(&sb, "%d. %s\n   URL: %s\n", i+1, res.Title, res.URL)

		if res.Snippet != "" {
			fmt.Fprintf(&sb, "   %s\n", res.Snippet)
		}
		sb.WriteString("\n")
	}

	return strings.TrimSuffix(sb.String(), "\n\n")
}
