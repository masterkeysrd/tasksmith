package api

import "time"

// MediaItem describes one file in a session's media store, as returned by the
// media list endpoint. Name is the file's name inside the session's media
// directory and Path is where it lives on the daemon host.
type MediaItem struct {
	SHA256     string    `json:"sha256"`
	Name       string    `json:"name"`
	MIMEType   string    `json:"mime_type,omitempty"`
	ByteSize   int64     `json:"byte_size"`
	Type       BlockType `json:"type,omitempty"`
	Source     string    `json:"source,omitempty"`
	Path       string    `json:"path"`
	MessageID  string    `json:"message_id,omitempty"`
	ToolCallID string    `json:"tool_call_id,omitempty"`
	Tool       string    `json:"tool,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	// Missing reports that the file was recorded but is no longer on disk.
	Missing bool `json:"missing,omitempty"`
}

// MediaList is one page of a session's media files, newest first.
type MediaList struct {
	Items []MediaItem `json:"items"`
	// NextCursor, when set, is passed as the cursor of the next request to
	// continue after the last item.
	NextCursor string `json:"next_cursor,omitempty"`
}

// MediaListOptions filters and pages a media list request.
type MediaListOptions struct {
	// Source keeps only files recorded with this source, such as
	// [MediaSourceGenerated] or [MediaSourceTool].
	Source string
	// Type keeps only files of this kind: [BlockImage], [BlockDocument],
	// [BlockAudio], or [BlockVideo].
	Type BlockType
	// Limit caps the page size; zero uses the daemon default.
	Limit int
	// Cursor continues after the NextCursor of a previous page.
	Cursor string
}
