package domain

import (
	"bytes"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Conversation/message limits (08 §2.14 #2, openapi Message*).
const (
	// MaxMessageBodyChars is the message body bound after trimming.
	MaxMessageBodyChars = 2000
	// PreviewRunes is the conversation-list preview length (no ellipsis appended).
	PreviewRunes = 80
)

// Conversation is one content.conversations row. The pair invariant is
// UserAID < UserBID (DB CHECK), normalized by NormalizePair.
type Conversation struct {
	ID            uuid.UUID
	UserAID       uuid.UUID
	UserBID       uuid.UUID
	LastMessageAt *time.Time
	CreatedAt     time.Time
}

// Message is one content.messages row.
type Message struct {
	ID             uuid.UUID
	ConversationID uuid.UUID
	SenderID       uuid.UUID
	ReceiverID     uuid.UUID
	Body           string
	ReadAt         *time.Time
	CreatedAt      time.Time
}

// PeerOf returns the other participant of the conversation, or false when me is
// not a participant (the caller renders 404, never 403).
func (c Conversation) PeerOf(me uuid.UUID) (uuid.UUID, bool) {
	switch me {
	case c.UserAID:
		return c.UserBID, true
	case c.UserBID:
		return c.UserAID, true
	default:
		return uuid.Nil, false
	}
}

// NormalizePair orders the two participant ids by UUID byte order so the
// conversation pair is unique (07 §3.9 CHECK user_a_id < user_b_id).
func NormalizePair(a, b uuid.UUID) (uuid.UUID, uuid.UUID) {
	if lessUUID(a, b) {
		return a, b
	}
	return b, a
}

// lessUUID compares the raw 16-byte representation, which is the order the DB
// CHECK constraint and the btree unique index use.
func lessUUID(a, b uuid.UUID) bool {
	return bytes.Compare(a[:], b[:]) < 0
}

// ValidatePeer refuses a conversation with oneself (422, openapi).
func ValidatePeer(caller, peer uuid.UUID) error {
	if caller == peer {
		return Unprocessable("不能给自己发私信。")
	}
	return nil
}

// ValidateMessageBody trims and bounds the body (1..2000 characters after
// trimming). Blank bodies are 422 per the contract, not 400.
func ValidateMessageBody(raw string) (string, error) {
	body := strings.TrimSpace(raw)
	if body == "" {
		return "", Unprocessable("私信正文不能为空。")
	}
	if utf8.RuneCountInString(body) > MaxMessageBodyChars {
		return "", Unprocessable("私信正文不能超过 2000 个字符。")
	}
	return body, nil
}

// Preview truncates a body to PreviewRunes Unicode characters without an
// ellipsis; shorter bodies are returned unchanged.
func Preview(body string) string {
	runes := []rune(body)
	if len(runes) <= PreviewRunes {
		return body
	}
	return string(runes[:PreviewRunes])
}
