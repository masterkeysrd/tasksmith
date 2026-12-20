package session

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/masterkeysrd/tasksmith/api"
	"github.com/masterkeysrd/tasksmith/internal/core/errs"
	"github.com/masterkeysrd/tasksmith/internal/core/hash"
	"github.com/masterkeysrd/tasksmith/internal/daemon/media"
)

// MediaPaths resolves where agent-produced media was saved, for API responses
// built from this session's messages. Media whose file is no longer on disk
// resolves to nothing, so clients never report a file that is gone as saved.
func (s *Session) MediaPaths() ConvertOption {
	return WithMediaPaths(func(sha256 string) string {
		if !s.mediaStore.Exists(sha256) {
			return ""
		}

		path, _ := s.mediaStore.Path(sha256)

		return path
	})
}

// ListMedia returns the files in the session's media store, newest first.
func (s *Session) ListMedia(opts api.MediaListOptions) (api.MediaList, error) {
	kind, err := storeKind(opts.Type)
	if err != nil {
		return api.MediaList{}, err
	}

	page, err := s.mediaStore.List(media.ListOptions{
		Source: opts.Source,
		Kind:   kind,
		Limit:  opts.Limit,
		Cursor: opts.Cursor,
	})
	if err != nil {
		return api.MediaList{}, err
	}

	items := make([]api.MediaItem, len(page.Entries))
	for i, listed := range page.Entries {
		items[i] = s.mediaItem(listed.Entry, listed.Missing)
	}

	return api.MediaList{Items: items, NextCursor: page.NextCursor}, nil
}

// ReadMedia returns the verified bytes of the file with the given content
// hash, together with its description.
func (s *Session) ReadMedia(sha256 string) ([]byte, api.MediaItem, error) {
	if !hash.IsValidSHA256(sha256) {
		return nil, api.MediaItem{}, errs.E(errs.Invalid, api.ErrCodeBadRequest, "media hash must be a SHA-256 digest")
	}

	entry, ok := s.mediaStore.Lookup(sha256)
	if !ok {
		return nil, api.MediaItem{}, mediaNotFound(sha256)
	}

	if !s.mediaStore.Exists(sha256) {
		return nil, api.MediaItem{}, mediaFileGone(entry)
	}

	data, err := s.mediaStore.Read(sha256)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, api.MediaItem{}, mediaFileGone(entry)
	}

	if err != nil {
		return nil, api.MediaItem{}, err
	}

	return data, s.mediaItem(entry, false), nil
}

func (s *Session) mediaItem(entry media.Entry, missing bool) api.MediaItem {
	path, _ := s.mediaStore.Path(entry.SHA256)

	return api.MediaItem{
		SHA256:     entry.SHA256,
		Name:       entry.File,
		MIMEType:   entry.MIMEType,
		ByteSize:   entry.ByteSize,
		Type:       mediaItemType(entry.MIMEType),
		Source:     entry.Source,
		Path:       path,
		MessageID:  entry.MessageID,
		ToolCallID: entry.ToolCallID,
		Tool:       entry.Tool,
		CreatedAt:  entry.CreatedAt,
		Missing:    missing,
	}
}

// mediaFileGone reports a recorded file that is no longer on disk. Downloads
// check the disk even when the store still caches the bytes, so they agree
// with the list's missing flag.
func mediaFileGone(entry media.Entry) error {
	return errs.E(
		errs.NotFound,
		api.ErrCodeNotFound,
		fmt.Sprintf("media %s was recorded but its file is no longer on disk", entry.File),
	)
}

func mediaNotFound(sha256 string) error {
	return errs.E(errs.NotFound, api.ErrCodeNotFound, fmt.Sprintf("media %s not found in this session", sha256))
}

// mediaItemType maps a MIME type to the block type clients render it as.
func mediaItemType(mimeType string) api.BlockType {
	mod, ok := media.ModalityForMIME(mimeType)
	if !ok {
		return ""
	}

	blockType, _ := blockTypeFor(mod)

	return blockType
}

// storeKind converts an API media type filter into the store's modality name.
func storeKind(blockType api.BlockType) (string, error) {
	switch blockType {
	case "":
		return "", nil
	case api.BlockImage:
		return string(media.ModalityImage), nil
	case api.BlockDocument:
		return string(media.ModalityPDF), nil
	case api.BlockAudio:
		return string(media.ModalityAudio), nil
	case api.BlockVideo:
		return string(media.ModalityVideo), nil
	default:
		return "", errs.E(
			errs.Invalid,
			api.ErrCodeBadRequest,
			fmt.Sprintf("media type must be image, document, audio, or video, got %q", blockType),
		)
	}
}

// blockTypeFor maps a media modality to the API block type that carries it.
func blockTypeFor(mod media.Modality) (api.BlockType, bool) {
	switch mod {
	case media.ModalityImage:
		return api.BlockImage, true
	case media.ModalityPDF:
		return api.BlockDocument, true
	case media.ModalityAudio:
		return api.BlockAudio, true
	case media.ModalityVideo:
		return api.BlockVideo, true
	default:
		return "", false
	}
}
