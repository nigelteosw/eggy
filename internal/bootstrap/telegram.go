package bootstrap

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/nigelteosw/eggy/internal/channel/telegram"
	"github.com/nigelteosw/eggy/internal/commands"
	"github.com/nigelteosw/eggy/internal/config"
	"github.com/nigelteosw/eggy/internal/panel"
	"github.com/nigelteosw/eggy/internal/ports"
)

// telegramWiring is everything the Telegram surface contributes to an App:
// the client and channel, the selector's tool, the webhook route, and the
// bot's command suggestions, resolved once instead of at four points in
// NewApp.
//
// Telegram is optional, and its absence is this struct's zero value — a
// web-only deployment gets no client, no channel, no selector tool, and no
// webhook route. Every method below is safe to call on that zero value.
type telegramWiring struct {
	client   *telegram.Client
	selector *telegram.Selector
	// Separate interface fields, assigned only when a client exists, so they
	// stay *true* nils. Assigning client unconditionally would box a nil
	// *telegram.Client into a non-nil interface, which compares non-nil while
	// wrapping a nil pointer and silently defeats router.New's and
	// NewWebhookHandler's nil checks.
	channel      ports.Channel
	acknowledger telegram.CallbackAcknowledger
	accounts     panel.AccountDirectory
	botUsername  string
	pairing      telegram.PairingConsumer
}

func newTelegramWiring(cfg config.Config, secrets config.Secrets, options AppOptions, accounts panel.AccountDirectory, pairing telegram.PairingConsumer) telegramWiring {
	if options.FakeAdapters || !cfg.TelegramEnabled() {
		return telegramWiring{accounts: accounts, pairing: pairing}
	}
	client := telegram.NewClient(options.TelegramBaseURL, secrets.TelegramBotToken, telegramChats(accounts), options.HTTPClient)
	username, err := client.GetMe(context.Background())
	if err != nil {
		options.Logger.Warn("failed to discover Telegram bot username; pairing disabled", "error", err)
	}
	return telegramWiring{
		client:       client,
		selector:     telegram.NewSelector(client, options.Now, 10*time.Minute),
		channel:      client,
		acknowledger: client,
		accounts:     accounts,
		botUsername:  username,
		pairing:      pairing,
	}
}

// telegramSenders maps a verified numeric sender to its account, from the
// configured list in either shape. Unmapped senders resolve to nothing.
func telegramSenders(accounts panel.AccountDirectory) telegram.SenderResolver {
	return func(sender int64) (string, bool) {
		for _, account := range accounts.Accounts() {
			if account.TelegramUserID == sender {
				return account.ID, true
			}
		}
		return "", false
	}
}

// telegramChats maps an account to its private chat: the sender ID, since a
// private chat with a bot is numbered by the person. An account without a
// Telegram sender has no chat, and the client reports that rather than
// borrowing someone else's.
func telegramChats(accounts panel.AccountDirectory) telegram.ChatResolver {
	return func(accountID string) (string, bool) {
		account, ok := accounts.Account(accountID)
		if !ok || account.TelegramUserID == 0 {
			return "", false
		}
		return strconv.FormatInt(account.TelegramUserID, 10), true
	}
}

// tools is the selector's tool, or nothing when Telegram is absent: an
// unconfigured capability costs no schema.
func (w telegramWiring) tools() []ports.Tool {
	if w.selector == nil {
		return nil
	}
	return []ports.Tool{w.selector.Tool()}
}

func (w telegramWiring) controls(service telegram.ControlService, now func() time.Time) *telegram.Control {
	if w.client == nil {
		return nil
	}
	return telegram.NewControl(w.client, service, now)
}

// webhook is the update route, or nil when Telegram is not configured;
// panel.NewHTTPHandler serves the path as unavailable for a nil handler.
//
// Gated on configuration alone, deliberately not on FakeAdapters: an
// integration test configures Telegram and posts updates here while every
// outbound call is faked, so the route must exist even when the client does
// not.
func (w telegramWiring) webhook(cfg config.Config, secrets config.Secrets, sink telegram.EventSink) http.Handler {
	if !cfg.TelegramEnabled() {
		return nil
	}
	handler := telegram.NewWebhookHandler(telegramSenders(w.accounts), secrets.TelegramWebhookSecret, sink, w.acknowledger)
	if w.pairing != nil {
		// Without a real client there is nobody to answer the attempt with;
		// a nil notifier keeps the redemption itself working.
		var notify telegram.PairingNotifier
		if w.client != nil {
			notify = w.client
		}
		handler.WithPairingConsumer(w.pairing, notify)
	}
	if w.client != nil {
		handler.WithFileDownloader(w.client).WithReplier(w.client)
	}
	if w.selector != nil {
		handler.WithSelectionResolver(w.selector.Resolve)
	}
	return handler
}

// registerCommands publishes the slash list (commands.Suggestions) as the
// suggestions Telegram shows in its composer. The default list is a user's:
// only what anyone can run. Every linked account's private chat then gets
// its own list for its role, so an admin sees the admin commands and a
// demoted admin stops seeing them at the next restart. Skills installed
// later appear after the next restart. A failure is logged, not fatal:
// refusing to boot over a cosmetic API call would turn a Telegram outage
// into an Eggy outage.
func (w telegramWiring) registerCommands(ctx context.Context, logger *slog.Logger, service *commands.CommandService) {
	if w.client == nil {
		return
	}
	menu := func(admin bool) []telegram.BotCommand {
		principal := ports.WithPrincipal(ctx, ports.Principal{AccountID: "menu", Admin: admin})
		list := commands.TelegramMenu(service.Suggestions(principal))
		out := make([]telegram.BotCommand, 0, len(list))
		for _, command := range list {
			out = append(out, telegram.BotCommand{Name: command.Name, Description: command.Description})
		}
		return out
	}
	if err := w.client.SetCommands(ctx, menu(false)); err != nil {
		logger.Warn("failed to register Telegram command suggestions", "error", err)
		return
	}
	if w.accounts == nil {
		return
	}
	for _, account := range w.accounts.Accounts() {
		if account.TelegramUserID == 0 {
			continue
		}
		if err := w.client.SetChatCommands(ctx, account.TelegramUserID, menu(account.Admin)); err != nil {
			logger.Warn("failed to register Telegram command suggestions for a chat", "account", account.ID, "error", err)
		}
	}
}
