package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/nigelteosw/eggy/internal/core/approvals"
	"github.com/nigelteosw/eggy/internal/ports"
)

// Telegram supports every optional channel affordance: bot API messages can
// be edited in place and the chat action doubles as a typing indicator.
var (
	_ ports.TrackableChannel = (*Client)(nil)
	_ ports.TypingChannel    = (*Client)(nil)
	_ ports.ImageChannel     = (*Client)(nil)
)

const maxMessageLength = 3500

// ChatResolver maps the acting account to the private chat the bot talks to
// it in. It is a closure over validated config, wired by bootstrap: an
// account with no Telegram sender resolves to nothing, and nothing is where
// its Telegram output goes -- never the first configured person's chat.
type ChatResolver func(accountID string) (chatID string, ok bool)

// FixedChat resolves every account to one chat. It is the single-owner
// shape and what tests use; a multi-account deployment never constructs it.
func FixedChat(chatID string) ChatResolver {
	return func(string) (string, bool) { return chatID, true }
}

// ErrNoRecipient reports a delivery for an account that has no Telegram
// chat: a web-only person, or a turn with no principal at all.
var ErrNoRecipient = errors.New("no Telegram chat for this account")

type Client struct {
	baseURL string
	token   string
	// chats resolves the destination chat from the principal on each call.
	// Telegram is one fixed conversation per person, so the chat is a
	// property of who Eggy is talking to rather than of the message.
	chats ChatResolver
	http  *http.Client
	// sleep waits out a rate limit; tests replace it to keep time still.
	sleep func(context.Context, time.Duration) error
}

func NewClient(baseURL, token string, chats ChatResolver, client *http.Client) *Client {
	if client == nil {
		client = http.DefaultClient
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), token: token, chats: chats, http: client, sleep: sleepContext}
}

// chatID is the one place a call learns which chat it is for.
func (c *Client) chatID(ctx context.Context) (string, error) {
	principal, _ := ports.PrincipalFromContext(ctx)
	chatID, ok := c.chats(principal.AccountID)
	if !ok || chatID == "" {
		return "", ErrNoRecipient
	}
	return chatID, nil
}

func (c *Client) Deliver(ctx context.Context, text string) error {
	_, err := c.deliver(ctx, text, nil)
	return err
}

func (c *Client) DeliverTrackable(ctx context.Context, text string) (string, error) {
	return c.deliver(ctx, text, nil)
}

func (c *Client) deliver(ctx context.Context, text string, extra map[string]any) (string, error) {
	chunks := splitMessage(text)
	var messageID string
	for i, chunk := range chunks {
		payloadExtra := map[string]any{"link_preview_options": map[string]bool{"is_disabled": true}}
		if i == len(chunks)-1 {
			for key, value := range extra {
				payloadExtra[key] = value
			}
		}
		id, err := c.sendMessage(ctx, chunk, payloadExtra)
		if err != nil {
			return messageID, err
		}
		messageID = id
	}
	return messageID, nil
}

func (c *Client) DeliverApproval(ctx context.Context, approval approvals.Approval) error {
	markup := map[string]any{"inline_keyboard": [][]map[string]string{{
		{"text": "Approve", "callback_data": "approval:" + approval.ID + ":approve"},
		{"text": "Decline", "callback_data": "approval:" + approval.ID + ":reject"},
	}}}
	text := approval.Summary
	if !approval.ExpiresAt.IsZero() {
		if !approval.CreatedAt.IsZero() && approval.ExpiresAt.After(approval.CreatedAt) {
			mins := int(approval.ExpiresAt.Sub(approval.CreatedAt).Minutes())
			if mins > 0 {
				text += fmt.Sprintf("\n\nExpires in %d min.", mins)
			}
		} else {
			text += "\n\nExpires at " + approval.ExpiresAt.UTC().Format("15:04 UTC") + "."
		}
	}
	_, err := c.deliver(ctx, text, map[string]any{"reply_markup": markup})
	return err
}

func (c *Client) DeliverSelection(ctx context.Context, prompt, selectionID string, options []SelectOption) error {
	rows := make([][]map[string]string, 0, len(options))
	for index, option := range options {
		callbackData := "select:" + selectionID + ":" + strconv.Itoa(index)
		if len(callbackData) > 64 {
			return errors.New("Telegram selection callback exceeds 64 bytes")
		}
		rows = append(rows, []map[string]string{{
			"text":          option.Label,
			"callback_data": callbackData,
		}})
	}
	_, err := c.deliver(ctx, prompt, map[string]any{
		"reply_markup": map[string]any{"inline_keyboard": rows},
	})
	return err
}

// DeleteMessage removes a message from the owner's chat. Telegram refuses a
// message that is too old or already gone; the caller treats that as a failed
// delete and leaves the message in place.
func (c *Client) DeleteMessage(ctx context.Context, messageID string) error {
	chatID, err := c.chatID(ctx)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, "deleteMessage", map[string]any{"chat_id": chatID, "message_id": messageID})
	return err
}

// ClearButtons removes a message's inline keyboard, leaving its text. A tapped
// choice loses its buttons so it cannot be tapped twice.
func (c *Client) ClearButtons(ctx context.Context, messageID string) error {
	chatID, err := c.chatID(ctx)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, "editMessageReplyMarkup", map[string]any{
		"chat_id": chatID, "message_id": messageID,
		"reply_markup": map[string]any{"inline_keyboard": [][]map[string]string{}},
	})
	return err
}

func (c *Client) EditText(ctx context.Context, messageID, text string) error {
	chatID, err := c.chatID(ctx)
	if err != nil {
		return err
	}
	build := func(html bool) map[string]any {
		payload := map[string]any{"chat_id": chatID, "message_id": messageID}
		if html {
			payload["text"] = toTelegramHTML(text)
			payload["parse_mode"] = "HTML"
		} else {
			payload["text"] = text
		}
		return payload
	}
	_, err = c.call(ctx, "editMessageText", build(true))
	if isParseError(err) {
		_, err = c.call(ctx, "editMessageText", build(false))
	}
	return err
}

// AnswerCallback acknowledges a button tap so Telegram stops showing the
// user a spinner. A non-empty text shows as a toast over the chat, which is
// how a setting tap says what it changed. It is not part of ports.Channel: it
// belongs to receiving an update.
func (c *Client) AnswerCallback(ctx context.Context, callbackQueryID, text string) error {
	body := map[string]any{"callback_query_id": callbackQueryID}
	if text != "" {
		body["text"] = text
	}
	_, err := c.call(ctx, "answerCallbackQuery", body)
	return err
}

func (c *Client) SendTyping(ctx context.Context) error {
	chatID, err := c.chatID(ctx)
	if err != nil {
		return err
	}
	_, err = c.call(ctx, "sendChatAction", map[string]any{"chat_id": chatID, "action": "typing"})
	return err
}

type BotCommand struct {
	Name        string
	Description string
}

func (c *Client) SetCommands(ctx context.Context, commands []BotCommand) error {
	_, err := c.call(ctx, "setMyCommands", map[string]any{"commands": commandPayload(commands)})
	return err
}

// SetChatCommands sets the / menu for one private chat, overriding the
// default list there: an admin's chat offers the admin's commands.
func (c *Client) SetChatCommands(ctx context.Context, chatID int64, commands []BotCommand) error {
	_, err := c.call(ctx, "setMyCommands", map[string]any{
		"commands": commandPayload(commands),
		"scope":    map[string]any{"type": "chat", "chat_id": chatID},
	})
	return err
}

func commandPayload(commands []BotCommand) []map[string]string {
	out := make([]map[string]string, 0, len(commands))
	for _, command := range commands {
		out = append(out, map[string]string{"command": command.Name, "description": command.Description})
	}
	return out
}

func (c *Client) GetMe(ctx context.Context) (string, error) {
	result, err := c.call(ctx, "getMe", map[string]any{})
	if err != nil {
		return "", err
	}
	var bot struct {
		Username string `json:"username"`
	}
	if err := json.Unmarshal(result, &bot); err != nil {
		return "", fmt.Errorf("decode Telegram bot identity: %w", err)
	}
	if strings.TrimSpace(bot.Username) == "" {
		return "", errors.New("Telegram bot has no username")
	}
	return bot.Username, nil
}

func (c *Client) sendMessage(ctx context.Context, text string, extra map[string]any) (string, error) {
	chatID, err := c.chatID(ctx)
	if err != nil {
		return "", err
	}
	return c.sendMessageTo(ctx, chatID, text, extra)
}

// DeliverToChat sends text to a chat named by the caller rather than resolved
// from the principal. It exists for the one sender with no account yet: the
// webhook answers a pairing attempt in the verified sender's own private chat.
// Everything else is delivered through chatID, to the acting account.
func (c *Client) DeliverToChat(ctx context.Context, chatID, text string) error {
	_, err := c.sendMessageTo(ctx, chatID, text, map[string]any{"link_preview_options": map[string]bool{"is_disabled": true}})
	return err
}

func (c *Client) sendMessageTo(ctx context.Context, chatID, text string, extra map[string]any) (string, error) {
	build := func(html bool) map[string]any {
		payload := map[string]any{"chat_id": chatID}
		if html {
			payload["text"] = toTelegramHTML(text)
			payload["parse_mode"] = "HTML"
		} else {
			payload["text"] = text
		}
		for key, value := range extra {
			payload[key] = value
		}
		return payload
	}
	result, err := c.call(ctx, "sendMessage", build(true))
	if isParseError(err) {
		result, err = c.call(ctx, "sendMessage", build(false))
	}
	if err != nil {
		return "", err
	}
	var parsed struct {
		MessageID int64 `json:"message_id"`
	}
	_ = json.Unmarshal(result, &parsed)
	return strconv.FormatInt(parsed.MessageID, 10), nil
}

func isParseError(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "can't parse entities")
}

func (c *Client) call(ctx context.Context, method string, payload any) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return c.post(ctx, method, "application/json", body)
}

// DeliverImage sends a drawn image as a photo. The bytes are uploaded rather
// than linked: Telegram fetching a URL would need the panel to be public, and
// the image to outlive its trace. The stored id plays no part here.
func (c *Client) DeliverImage(ctx context.Context, _ string, image ports.ContentPart) error {
	chatID, err := c.chatID(ctx)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("chat_id", chatID); err != nil {
		return err
	}
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="photo"; filename="`+image.UploadName()+`"`)
	header.Set("Content-Type", image.MediaType)
	file, err := form.CreatePart(header)
	if err != nil {
		return err
	}
	if _, err := file.Write(image.Data); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	_, err = c.post(ctx, "sendPhoto", form.FormDataContentType(), body.Bytes())
	return err
}

// maxRateLimitAttempts and maxRateLimitWait bound how long a send waits out
// Telegram's rate limit before reporting it: a reply that would arrive minutes
// late is better reported as late than held.
const (
	maxRateLimitAttempts = 3
	maxRateLimitWait     = 30 * time.Second
)

// RateLimitError is Telegram refusing a request with 429 and naming when to
// ask again, after the client has waited as long as it will.
type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("Telegram rate limit: retry after %s", e.RetryAfter)
}

// post sends one Bot API request and unwraps Telegram's {"ok", "result"}
// envelope, for a JSON call and an upload alike. An explicit 429 is the one
// refusal it repeats: Telegram has said it delivered nothing and when to ask
// again, so a replay cannot duplicate a message. A transport failure is never
// repeated, because the request may have been delivered before it failed.
func (c *Client) post(ctx context.Context, method, contentType string, body []byte) (json.RawMessage, error) {
	for attempt := 1; ; attempt++ {
		result, err := c.postOnce(ctx, method, contentType, body)
		var limited *RateLimitError
		if !errors.As(err, &limited) || attempt == maxRateLimitAttempts || limited.RetryAfter > maxRateLimitWait {
			return result, err
		}
		if err := c.sleep(ctx, limited.RetryAfter); err != nil {
			return nil, err
		}
	}
}

// sleepContext waits d or until ctx ends, whichever is first.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) postOnce(ctx context.Context, method, contentType string, body []byte) (json.RawMessage, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/bot"+c.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", contentType)
	response, err := c.http.Do(request)
	if err != nil {
		// The transport error names the request URL, and the bot token is
		// in its path. Keep the message fixed so no error ever carries it.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("Telegram request failed")
	}
	defer response.Body.Close()
	var result struct {
		OK          bool            `json:"ok"`
		ErrorCode   int             `json:"error_code"`
		Description string          `json:"description"`
		Result      json.RawMessage `json:"result"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return nil, fmt.Errorf("Telegram returned HTTP %d", response.StatusCode)
		}
		return nil, fmt.Errorf("decode Telegram response: %w", err)
	}
	if !result.OK {
		if result.ErrorCode == http.StatusTooManyRequests && result.Parameters.RetryAfter > 0 {
			return nil, &RateLimitError{RetryAfter: time.Duration(result.Parameters.RetryAfter) * time.Second}
		}
		if result.Description == "" {
			result.Description = fmt.Sprintf("Telegram returned HTTP %d", response.StatusCode)
		}
		return nil, errors.New(result.Description)
	}
	return result.Result, nil
}

// fenceClose ends a code block a chunk boundary cut through.
const fenceClose = "\n```"

// splitMessage breaks text into chunks that fit Telegram's message length
// limit, preferring to cut at the last newline within the window so
// paragraphs and code fences are not split mid-line where avoidable. Each
// chunk is formatted on its own, so a code block a cut runs through is closed
// at the end of one chunk and reopened, with its language, at the start of
// the next; otherwise neither half would render as code.
func splitMessage(text string) []string {
	runes := []rune(text)
	if len(runes) <= maxMessageLength {
		return []string{text}
	}
	var chunks []string
	reopen := ""
	// Long thinking is split like anything else, but every part keeps the
	// prefix so each renders as its own folded quote, and no fence is closed
	// inside it: the quote is plain text.
	thinking := strings.HasPrefix(text, ports.ThinkingPrefix)
	for {
		budget := maxMessageLength - len([]rune(reopen))
		if len(runes) <= budget {
			chunks = append(chunks, reopen+string(runes))
			return chunks
		}
		// Room is kept for closing a fence, whether or not one is open.
		window := runes[:budget-len(fenceClose)]
		cut := lastIndexRune(window, '\n')
		if cut <= 0 {
			cut = len(window)
		}
		chunk := reopen + string(runes[:cut])
		reopen = ""
		if thinking {
			reopen = ports.ThinkingPrefix
		} else if opener := openFence(chunk); opener != "" {
			chunk += fenceClose
			reopen = opener + "\n"
		}
		chunks = append(chunks, chunk)
		runes = runes[cut:]
		for len(runes) > 0 && runes[0] == '\n' {
			runes = runes[1:]
		}
	}
}

// openFence returns the opening line of a code block text leaves open, such
// as "```go", or "" when every fence in it is closed.
func openFence(text string) string {
	opener := ""
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "```") {
			continue
		}
		if opener == "" {
			opener = strings.TrimSpace(line)
		} else {
			opener = ""
		}
	}
	return opener
}

func lastIndexRune(runes []rune, target rune) int {
	for i := len(runes) - 1; i >= 0; i-- {
		if runes[i] == target {
			return i
		}
	}
	return -1
}
