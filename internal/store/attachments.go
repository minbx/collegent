package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/store/dbgen"
)

// NewAttachment is an uploaded file or image.
type NewAttachment struct {
	ConversationID, CreatedBy, Name, MIME, Kind string
	Data                                        []byte
	Text, Info                                  string
}

// AttachmentData is an attachment with its content.
type AttachmentData struct {
	core.Attachment
	Data []byte
	Text string
	Sent bool
}

func toAttachment(a dbgen.Attachment) AttachmentData {
	return AttachmentData{
		Attachment: core.Attachment{ID: a.ID, ConversationID: a.ConversationID, Name: a.Name, MIME: a.Mime, Size: a.Size,
			Kind: a.Kind, Info: a.Info, TextChars: len([]rune(a.Text)), CreatedAt: a.CreatedAt},
		Data: a.Data, Text: a.Text, Sent: a.Sent,
	}
}

func (s *Store) CreateAttachment(ctx context.Context, n NewAttachment) (core.Attachment, error) {
	r, err := s.q.CreateAttachment(ctx, dbgen.CreateAttachmentParams{
		ConversationID: n.ConversationID, CreatedBy: strPtr(n.CreatedBy), Name: n.Name, Mime: n.MIME, Size: int64(len(n.Data)),
		Kind: n.Kind, Data: n.Data, Text: n.Text, Info: n.Info,
	})
	if err != nil {
		return core.Attachment{}, err
	}
	return core.Attachment{ID: r.ID, ConversationID: r.ConversationID, Name: r.Name, MIME: r.Mime, Size: r.Size, Kind: r.Kind,
		Info: r.Info, TextChars: len([]rune(n.Text)), CreatedAt: r.CreatedAt}, nil
}

func (s *Store) GetAttachment(ctx context.Context, id string) (AttachmentData, error) {
	a, err := s.q.GetAttachment(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) || isInvalidInput(err) {
		return AttachmentData{}, ErrNotFound
	}
	if err != nil {
		return AttachmentData{}, err
	}
	return toAttachment(a), nil
}

// ListAttachments returns the attachments with these IDs (unknown IDs are
// left out), oldest first.
func (s *Store) ListAttachments(ctx context.Context, ids []string) ([]AttachmentData, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.q.ListAttachments(ctx, ids)
	if isInvalidInput(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := make([]AttachmentData, 0, len(rows))
	for _, a := range rows {
		out = append(out, toAttachment(a))
	}
	return out, nil
}

func (s *Store) MarkAttachmentsSent(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	return s.q.MarkAttachmentsSent(ctx, ids)
}

// DeleteUnsentAttachment removes an attachment the user took back before
// sending; it reports whether one was removed.
func (s *Store) DeleteUnsentAttachment(ctx context.Context, id string) (bool, error) {
	n, err := s.q.DeleteUnsentAttachment(ctx, id)
	if isInvalidInput(err) {
		return false, nil
	}
	return n > 0, err
}

// DeleteStaleAttachments removes uploads never sent within ttlHours hours.
func (s *Store) DeleteStaleAttachments(ctx context.Context, ttlHours int) (int64, error) {
	return s.q.DeleteStaleAttachments(ctx, int32(ttlHours))
}
