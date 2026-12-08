package http

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	privateapi "jufe-algo/api/gen/go/private"
	contentapp "jufe-algo/internal/content/app"
	"jufe-algo/internal/content/internal/domain"
	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

// --- contract projections ---------------------------------------------------

// toAPIBulletinListItem omits content_md on purpose (list contract).
func toAPIBulletinListItem(bulletin domain.Bulletin) privateapi.BulletinListItem {
	return privateapi.BulletinListItem{
		Id: bulletin.ID, Title: bulletin.Title, IsPinned: bulletin.IsPinned,
		AuthorId: bulletin.AuthorID, AuthorName: bulletin.AuthorName,
		CreatedAt: bulletin.CreatedAt, UpdatedAt: bulletin.UpdatedAt,
	}
}

// toAPIBulletin includes the Markdown source (detail contract).
func toAPIBulletin(bulletin domain.Bulletin) privateapi.Bulletin {
	return privateapi.Bulletin{
		Id: bulletin.ID, Title: bulletin.Title, IsPinned: bulletin.IsPinned,
		AuthorId: bulletin.AuthorID, AuthorName: bulletin.AuthorName,
		ContentMd: bulletin.ContentMD,
		CreatedAt: bulletin.CreatedAt, UpdatedAt: bulletin.UpdatedAt,
	}
}

// toAPIConversationSummary maps the read-time conversation projection.
func toAPIConversationSummary(summary contentapp.ConversationSummary) privateapi.ConversationSummary {
	return privateapi.ConversationSummary{
		Id: summary.ID, PeerUserId: summary.PeerID, PeerName: summary.PeerName,
		LastMessageAt: summary.LastMessageAt, LastMessagePreview: summary.LastMessagePreview,
		UnreadCount: summary.UnreadCount, CreatedAt: summary.CreatedAt,
	}
}

// toAPIMessage maps one stored private message.
func toAPIMessage(message domain.Message) privateapi.Message {
	return privateapi.Message{
		Id: message.ID, ConversationId: message.ConversationID,
		SenderId: message.SenderID, ReceiverId: message.ReceiverID,
		Body: message.Body, ReadAt: message.ReadAt, CreatedAt: message.CreatedAt,
	}
}

// toAPIBroadcast maps the broadcast record returned by POST /api/broadcasts.
func toAPIBroadcast(broadcast domain.Broadcast) privateapi.Broadcast {
	return privateapi.Broadcast{
		Id: broadcast.ID, AuthorId: broadcast.AuthorID, AuthorName: broadcast.AuthorName,
		Title: broadcast.Title, Body: broadcast.Body, CreatedAt: broadcast.CreatedAt,
	}
}

// toAPIBroadcastInbox maps a message-center row (broadcast + my delivery).
func toAPIBroadcastInbox(item contentapp.BroadcastInboxItem) privateapi.BroadcastInboxItem {
	broadcast := item.Broadcast
	return privateapi.BroadcastInboxItem{
		Id: broadcast.ID, Title: broadcast.Title, Body: broadcast.Body,
		AuthorId: broadcast.AuthorID, AuthorName: broadcast.AuthorName,
		CreatedAt: broadcast.CreatedAt, ReadAt: item.ReadAt,
	}
}

// --- keyset cursors ---------------------------------------------------------

// encodeTimeCursor encodes "<RFC3339Nano>|<uuid>" with the shared TTL.
func (h *PrivateHandler) encodeTimeCursor(createdAt time.Time, id uuid.UUID) (string, error) {
	key := createdAt.UTC().Format(time.RFC3339Nano) + "|" + id.String()
	return httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
}

// decodeTimeCursor parses the shared "<RFC3339Nano>|<uuid>" cursor key.
func (h *PrivateHandler) decodeTimeCursor(raw string) (time.Time, uuid.UUID, error) {
	cursor, err := httpkit.DecodeCursor(raw, h.clock.Now())
	if err != nil {
		return time.Time{}, uuid.Nil, err
	}
	stamp, rawID, ok := strings.Cut(cursor.Key, "|")
	if !ok {
		return time.Time{}, uuid.Nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return time.Time{}, uuid.Nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	id, err := uuid.Parse(rawID)
	if err != nil {
		return time.Time{}, uuid.Nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return createdAt, id, nil
}

// encodeBulletinCursor encodes "<pinned>|<RFC3339Nano>|<uuid>".
func (h *PrivateHandler) encodeBulletinCursor(cursor *contentapp.BulletinCursor) (string, error) {
	key := strconv.FormatBool(cursor.IsPinned) + "|" +
		cursor.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + cursor.ID.String()
	return httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
}

// decodeBulletinCursor parses the three-part bulletin cursor.
func (h *PrivateHandler) decodeBulletinCursor(raw string) (*contentapp.BulletinCursor, error) {
	cursor, err := httpkit.DecodeCursor(raw, h.clock.Now())
	if err != nil {
		return nil, err
	}
	parts := strings.Split(cursor.Key, "|")
	if len(parts) != 3 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	pinned, err := strconv.ParseBool(parts[0])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	id, err := uuid.Parse(parts[2])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &contentapp.BulletinCursor{IsPinned: pinned, CreatedAt: createdAt, ID: id}, nil
}

// --- optional cursor adapters ----------------------------------------------

// bulletinBefore decodes the bulletin cursor when present.
func (h *PrivateHandler) bulletinBefore(raw *string) (*contentapp.BulletinCursor, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	return h.decodeBulletinCursor(*raw)
}

// encodeConversationCursor encodes "<last_message_at or empty>|<created>|<uuid>".
func (h *PrivateHandler) encodeConversationCursor(cursor *contentapp.ConversationCursor) (string, error) {
	last := ""
	if cursor.LastMessageAt != nil {
		last = cursor.LastMessageAt.UTC().Format(time.RFC3339Nano)
	}
	key := last + "|" + cursor.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + cursor.ID.String()
	return httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
}

// decodeConversationCursor parses the NULL-aware conversation keyset cursor.
func (h *PrivateHandler) decodeConversationCursor(raw string) (*contentapp.ConversationCursor, error) {
	cursor, err := httpkit.DecodeCursor(raw, h.clock.Now())
	if err != nil {
		return nil, err
	}
	parts := strings.Split(cursor.Key, "|")
	if len(parts) != 3 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	var lastMessageAt *time.Time
	if parts[0] != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, parts[0])
		if parseErr != nil {
			return nil, problem.ErrInvalid("参数 cursor 不合法。")
		}
		lastMessageAt = &parsed
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	id, err := uuid.Parse(parts[2])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &contentapp.ConversationCursor{LastMessageAt: lastMessageAt, CreatedAt: createdAt, ID: id}, nil
}

// conversationBefore decodes the conversation cursor when present.
func (h *PrivateHandler) conversationBefore(raw *string) (*contentapp.ConversationCursor, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	return h.decodeConversationCursor(*raw)
}

// messageBefore decodes the message cursor when present.
func (h *PrivateHandler) messageBefore(raw *string) (*contentapp.MessageCursor, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	createdAt, id, err := h.decodeTimeCursor(*raw)
	if err != nil {
		return nil, err
	}
	return &contentapp.MessageCursor{CreatedAt: createdAt, ID: id}, nil
}

// encodeBroadcastCursor encodes the received (unread, created, id) cursor or the
// sent (created, id) cursor.
func (h *PrivateHandler) encodeBroadcastCursor(cursor *contentapp.BroadcastCursor) (string, error) {
	if cursor.Unread == nil {
		return h.encodeTimeCursor(cursor.CreatedAt, cursor.ID)
	}
	key := strconv.FormatBool(*cursor.Unread) + "|" +
		cursor.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + cursor.ID.String()
	return httpkit.EncodeCursor(key, h.clock.Now().Add(httpkit.DefaultCursorTTL))
}

// decodeBroadcastCursor parses the cursor for the requested scope: received pages
// carry the unread flag, sent pages are time-only.
func (h *PrivateHandler) decodeBroadcastCursor(raw, scope string) (*contentapp.BroadcastCursor, error) {
	if scope == contentapp.BroadcastScopeSent {
		createdAt, id, err := h.decodeTimeCursor(raw)
		if err != nil {
			return nil, err
		}
		return &contentapp.BroadcastCursor{CreatedAt: createdAt, ID: id}, nil
	}
	cursor, err := httpkit.DecodeCursor(raw, h.clock.Now())
	if err != nil {
		return nil, err
	}
	parts := strings.Split(cursor.Key, "|")
	if len(parts) != 3 {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	unread, err := strconv.ParseBool(parts[0])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	id, err := uuid.Parse(parts[2])
	if err != nil {
		return nil, problem.ErrInvalid("参数 cursor 不合法。")
	}
	return &contentapp.BroadcastCursor{Unread: &unread, CreatedAt: createdAt, ID: id}, nil
}

// broadcastBefore decodes the broadcast cursor when present (scope-aware).
func (h *PrivateHandler) broadcastBefore(raw *string, scope string) (*contentapp.BroadcastCursor, error) {
	if raw == nil || *raw == "" {
		return nil, nil
	}
	return h.decodeBroadcastCursor(*raw, scope)
}

// --- page links -------------------------------------------------------------

// links renders the six page members for a base path + preserved query params.
func (h *PrivateHandler) links(path string, query url.Values, limit int, current, next string) httpkit.Links {
	if query == nil {
		query = url.Values{}
	}
	base := &url.URL{Path: path, RawQuery: query.Encode()}
	return httpkit.BuildLinks(base, limit, httpkit.PageCursors{Current: current, Next: next})
}

// nextBulletinCursor encodes page.Next when present (empty means last page).
func (h *PrivateHandler) nextBulletinCursor(next *contentapp.BulletinCursor) (string, error) {
	if next == nil {
		return "", nil
	}
	return h.encodeBulletinCursor(next)
}
