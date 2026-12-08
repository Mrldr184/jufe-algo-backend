package repo

import (
	"jufe-algo/internal/content/internal/domain"
	contentrepo "jufe-algo/internal/content/internal/repo/db"
)

// toBulletin maps a content.bulletins row to the domain value.
func toBulletin(row contentrepo.ContentBulletin) domain.Bulletin {
	return domain.Bulletin{
		ID: row.ID, Title: row.Title, ContentMD: row.ContentMd, IsPinned: row.IsPinned,
		AuthorID: row.AuthorID, AuthorName: row.AuthorName,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

// toConversation maps a content.conversations row to the domain value.
func toConversation(row contentrepo.ContentConversation) domain.Conversation {
	return domain.Conversation{
		ID: row.ID, UserAID: row.UserAID, UserBID: row.UserBID,
		LastMessageAt: row.LastMessageAt, CreatedAt: row.CreatedAt,
	}
}

// toMessage maps a content.messages row to the domain value.
func toMessage(row contentrepo.ContentMessage) domain.Message {
	return domain.Message{
		ID: row.ID, ConversationID: row.ConversationID,
		SenderID: row.SenderID, ReceiverID: row.ReceiverID,
		Body: row.Body, ReadAt: row.ReadAt, CreatedAt: row.CreatedAt,
	}
}

// toBroadcast maps a content.broadcasts row to the domain value.
func toBroadcast(row contentrepo.ContentBroadcast) domain.Broadcast {
	return domain.Broadcast{
		ID: row.ID, AuthorID: row.AuthorID, AuthorName: row.AuthorName,
		Title: row.Title, Body: row.Body, CreatedAt: row.CreatedAt,
	}
}
