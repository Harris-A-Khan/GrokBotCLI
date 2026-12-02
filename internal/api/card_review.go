package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"gb/internal/box"
)

var ErrCardUnconfirmed = errors.New("card action unconfirmed; check the conversation before trying again")

type EmailDraft struct {
	From    string   `json:"from"`
	To      []string `json:"to"`
	CC      []string `json:"cc,omitempty"`
	BCC     []string `json:"bcc,omitempty"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
}

type CardReview struct {
	EntryID     string
	SessionID   string
	Email       *EmailDraft
	ReplyTo     string
	Unavailable string
	Question    *Widget
	route       *DraftRoute
}

type DraftRoute struct {
	Platform         string            `json:"platform"`
	Mailbox          string            `json:"mailbox"`
	Provider         string            `json:"providerIdentifier"`
	ReplyToMessageID string            `json:"replyToMessageId"`
	Attachments      []json.RawMessage `json:"attachments"`
	MacMail          json.RawMessage   `json:"macMail"`
	RestMCP          json.RawMessage   `json:"restMcp"`
	SignatureHTML    string            `json:"signatureHtml"`
}

type VerifiedDraftRoute struct {
	Platform         string   `json:"platform"`
	SendingAddress   string   `json:"sendingAddress"`
	SendingAddresses []string `json:"sendingAddresses"`
	ReplyTo          string   `json:"replyTo"`
}

// ReviewCard returns cards that the terminal can display and handle.
func (e *Entry) ReviewCard() *CardReview {
	if e.ID == "" || e.Kind != "send-message" || e.Message == nil {
		return nil
	}
	review := &CardReview{EntryID: e.ID, SessionID: e.SessionID}
	if e.Message.Type == "widget" && e.PendingCard() != nil {
		review.Question = e.Message.Widget
		if len(review.Question.Options) == 0 {
			review.Unavailable = "This question requires a custom answer. Open it in the desktop app."
		}
		return review
	}
	if e.Message.Type != "email-draft" || (e.DraftSendState != "" && e.DraftSendState != "editable") || e.DraftSaveState != "" {
		return nil
	}
	var draft *EmailDraft
	if json.Unmarshal(e.Message.Draft, &draft) != nil || draft == nil {
		return nil
	}
	review.Email, review.route = draft, e.DraftRoute
	senderVerified := false
	if verified := e.DraftRouteVerified; verified != nil && verified.Platform == "email" {
		review.ReplyTo = verified.ReplyTo
		sender := verified.SendingAddress
		for _, address := range verified.SendingAddresses {
			if strings.EqualFold(address, draft.From) {
				sender = address
				break
			}
		}
		if sender != "" {
			draft.From = sender
			senderVerified = true
		}
	}
	switch {
	case e.DraftRoute == nil || e.DraftRoute.Platform != "email" || !senderVerified:
		review.Unavailable = "The sender is unverified. Review this draft in the desktop app."
	case len(e.DraftRoute.Attachments) > 0 || e.DraftRoute.SignatureHTML != "" || (len(e.DraftRoute.MacMail) > 0 && string(e.DraftRoute.MacMail) != "null"):
		review.Unavailable = "This draft has mail details that require the desktop app."
	case draft.From == "" || len(draft.To)+len(draft.CC)+len(draft.BCC) == 0 || strings.TrimSpace(draft.Body) == "":
		review.Unavailable = "The draft is incomplete. Review it in the desktop app."
	}
	return review
}

// SubmitReview re-reads the exact entry before acting, so edits, replacements
// and cards already handled elsewhere cannot silently use a stale preview.
func (a *API) SubmitReview(ctx context.Context, agentID string, reviewed CardReview, response CardResponse) error {
	page, err := a.Tail(ctx, agentID, 200, 0)
	if err != nil {
		return err
	}
	var current *CardReview
	for i := range page.Entries {
		e := &page.Entries[i]
		if e.DraftReplaces == reviewed.EntryID {
			return errors.New("the draft was replaced; open the new card to review it")
		}
		if e.ID == reviewed.EntryID {
			current = e.ReviewCard()
		}
	}
	if current == nil {
		return errors.New("the card is no longer pending in this conversation")
	}
	if !reflect.DeepEqual(*current, reviewed) {
		return errors.New("the card changed; close and reopen the review before submitting")
	}
	if current.Unavailable != "" {
		return errors.New(current.Unavailable)
	}

	request := map[string]any{"agentId": agentID, "entryId": current.EntryID}
	if current.SessionID != "" {
		request["sessionId"] = current.SessionID
	}
	var method string
	switch {
	case current.Email != nil:
		switch response.Action {
		case "send":
			method = "SendGrokBotDraft"
			request["email"] = current.Email
		case "discard":
			method = "DiscardGrokBotDraft"
		}
	case current.Question != nil:
		if response.Action == "dismiss" {
			method = "DismissGrokBotWidget"
		}
		if response.Action == "answer" {
			var values []string
			for _, option := range response.Values {
				value, err := pickOption(current.Question, option)
				if err != nil {
					return err
				}
				values = append(values, value)
			}
			if response.Custom != "" && (current.Question.AllowCustom || len(current.Question.Options) == 0) {
				values = append(values, response.Custom)
			}
			if len(values) == 0 || len(values) > 1 && !current.Question.MultiSelect {
				return errors.New("choose a valid answer")
			}
			method = "RespondGrokBotWidget"
			request["value"] = strings.Join(values, "\n")
		}
	}
	if method == "" {
		return errors.New("unsupported action for this card")
	}
	var result struct {
		Accepted bool `json:"accepted"`
		Refusal  *struct {
			Code    string `json:"failureCode"`
			Message string `json:"message"`
		} `json:"refusal"`
	}
	if err := box.Backend(ctx, a.P, "aiserver.v1.GrokBotService/"+method, request, &result); err != nil {
		return fmt.Errorf("%w: %v", ErrCardUnconfirmed, err)
	}
	if result.Refusal != nil {
		return errors.New(firstNonEmpty(result.Refusal.Message, result.Refusal.Code, "Grok Bot refused the action"))
	}
	if !result.Accepted {
		return ErrCardUnconfirmed
	}
	return nil
}
