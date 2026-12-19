package tools

import (
	"path/filepath"

	"github.com/masterkeysrd/loom/message"
	"github.com/masterkeysrd/loom/tool"
	"github.com/masterkeysrd/tasksmith/api"
)

func outputContent(out any) message.Content {
	switch o := out.(type) {
	case api.LoadSkillOutput:
		return loadSkillContent(o)
	case api.ToolSearchOutput:
		return toolSearchContent(o)
	case api.ViewOutput:
		return viewContent(o)
	case tool.ContentProvider:
		return o.ToolContent()
	case tool.TextContentProvider:
		return message.Content{&message.TextBlock{Text: o.TextContent()}}
	case string:
		return message.Content{&message.TextBlock{Text: o}}
	default:
		return nil
	}
}

func loadSkillContent(o api.LoadSkillOutput) message.Content {
	content := make(message.Content, 0, len(o.Tools)+1)

	content = append(content, &message.TextBlock{Text: o.TextContent()})
	for _, name := range o.Tools {
		content = append(content, &message.ToolReferenceBlock{ToolName: name})
	}

	return content
}

func toolSearchContent(o api.ToolSearchOutput) message.Content {
	if len(o.Tools) == 0 {
		return message.Content{&message.TextBlock{Text: "No matching tools found."}}
	}

	content := make(message.Content, 0, len(o.Tools))
	for _, name := range o.Tools {
		content = append(content, &message.ToolReferenceBlock{ToolName: name})
	}

	return content
}

func viewContent(o api.ViewOutput) message.Content {
	if o.MimeType == "" {
		return nil
	}

	content := message.Content{&message.TextBlock{Text: o.Content}}
	if o.Omitted || o.Hash == "" || o.ByteSize <= 0 {
		return content
	}

	extras := map[string]any{
		api.MediaExtraSHA256:      o.Hash,
		api.MediaExtraByteSize:    o.ByteSize,
		api.MediaExtraDisplayName: filepath.Base(o.Path),
	}
	if o.Pages != "" {
		extras[api.MediaExtraPages] = o.Pages
	}

	switch o.Modality {
	case "image":
		content = append(content, &message.ImageBlock{MIMEType: o.MimeType, Extras: extras})
	case "pdf":
		content = append(content, &message.DocumentBlock{MIMEType: o.MimeType, Extras: extras})
	case "audio":
		content = append(content, &message.AudioBlock{MIMEType: o.MimeType, Extras: extras})
	case "video":
		content = append(content, &message.VideoBlock{MIMEType: o.MimeType, Extras: extras})
	}

	return content
}
