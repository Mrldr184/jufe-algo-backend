package http

import (
	"context"
	"net/url"

	privateapi "jufe-algo/api/gen/go/private"
	contentapp "jufe-algo/internal/content/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/httpkit"
)

// GetConversations implements GET /api/conversations (my conversations only).
func (h *PrivateHandler) GetConversations(ctx context.Context, request privateapi.GetConversationsRequestObject) (privateapi.GetConversationsResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := h.limit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	before, err := h.conversationBefore(request.Params.Cursor)
	if err != nil {
		return nil, err
	}
	page, err := h.service.ListConversations(ctx, actor, before, limit)
	if err != nil {
		return nil, mapError(err)
	}
	next, err := h.nextConversationCursor(page.Next)
	if err != nil {
		return nil, err
	}
	links := h.links("/api/conversations", url.Values{}, limit, httpkit.StrOr(request.Params.Cursor), next)
	items := make([]privateapi.ConversationSummary, 0, len(page.Items))
	for _, summary := range page.Items {
		items = append(items, toAPIConversationSummary(summary))
	}
	return privateapi.GetConversations200JSONResponse(privateapi.ConversationsPage{
		Items: items, Self: links.Self, First: links.First, Last: links.Last,
		Next: links.Next, Prev: links.Prev,
	}), nil
}

// nextConversationCursor encodes the conversation keyset continuation.
func (h *PrivateHandler) nextConversationCursor(next *contentapp.ConversationCursor) (string, error) {
	if next == nil {
		return "", nil
	}
	return h.encodeConversationCursor(next)
}

// PostConversation implements POST /api/conversations (get-or-create).
func (h *PrivateHandler) PostConversation(ctx context.Context, request privateapi.PostConversationRequestObject) (privateapi.PostConversationResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	result, err := h.service.OpenConversation(ctx, actor, request.Body.PeerUserId)
	if err != nil {
		return nil, mapError(err)
	}
	body := toAPIConversationSummary(result.Summary)
	if !result.Created {
		return privateapi.PostConversation200JSONResponse(body), nil
	}
	location := "/api/conversations/" + result.Summary.ID.String()
	return privateapi.PostConversation201JSONResponse{
		Body:    body,
		Headers: privateapi.PostConversation201ResponseHeaders{Location: &location},
	}, nil
}

// PatchConversation implements PATCH /api/conversations/{id} (mark read).
func (h *PrivateHandler) PatchConversation(ctx context.Context, request privateapi.PatchConversationRequestObject) (privateapi.PatchConversationResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	receipt, err := h.service.MarkConversationRead(ctx, actor, request.Id)
	if err != nil {
		return nil, mapError(err)
	}
	return privateapi.PatchConversation200JSONResponse(privateapi.ConversationReadReceipt{
		Read: receipt.Read, UnreadCount: receipt.UnreadCount,
	}), nil
}

// GetConversationMessages implements GET /api/conversations/{id}/messages.
func (h *PrivateHandler) GetConversationMessages(ctx context.Context, request privateapi.GetConversationMessagesRequestObject) (privateapi.GetConversationMessagesResponseObject, error) {
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := h.limit(request.Params.Limit)
	if err != nil {
		return nil, err
	}
	before, err := h.messageBefore(request.Params.Cursor)
	if err != nil {
		return nil, err
	}
	page, err := h.service.ListMessages(ctx, actor, request.Id, before, limit)
	if err != nil {
		return nil, mapError(err)
	}
	next, err := h.nextMessageCursor(page.Next)
	if err != nil {
		return nil, err
	}
	path := "/api/conversations/" + request.Id.String() + "/messages"
	links := h.links(path, url.Values{}, limit, httpkit.StrOr(request.Params.Cursor), next)
	items := make([]privateapi.Message, 0, len(page.Items))
	for _, message := range page.Items {
		items = append(items, toAPIMessage(message))
	}
	return privateapi.GetConversationMessages200JSONResponse(privateapi.MessagesPage{
		Items: items, Self: links.Self, First: links.First, Last: links.Last,
		Next: links.Next, Prev: links.Prev,
	}), nil
}

// nextMessageCursor encodes the message keyset continuation.
func (h *PrivateHandler) nextMessageCursor(next *contentapp.MessageCursor) (string, error) {
	if next == nil {
		return "", nil
	}
	return h.encodeTimeCursor(next.CreatedAt, next.ID)
}

// PostConversationMessage implements POST /api/conversations/{id}/messages.
func (h *PrivateHandler) PostConversationMessage(ctx context.Context, request privateapi.PostConversationMessageRequestObject) (privateapi.PostConversationMessageResponseObject, error) {
	if err := httpkit.RequireBody(request.Body); err != nil {
		return nil, err
	}
	actor, err := authz.FromContext(ctx)
	if err != nil {
		return nil, err
	}
	message, err := h.service.SendMessage(ctx, actor, request.Id, request.Body.Body)
	if err != nil {
		return nil, mapError(err)
	}
	location := "/api/conversations/" + request.Id.String() + "/messages/" + message.ID.String()
	return privateapi.PostConversationMessage201JSONResponse{
		Body:    toAPIMessage(message),
		Headers: privateapi.PostConversationMessage201ResponseHeaders{Location: &location},
	}, nil
}
