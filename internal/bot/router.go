package bot

import (
	"context"
	"errors"
	"log/slog"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/s2gamb/bot-go/internal/config"
	"github.com/s2gamb/bot-go/internal/format"
	"github.com/s2gamb/bot-go/internal/sdp"
	"github.com/s2gamb/bot-go/internal/store"
)

type authSession struct {
	Record *store.TechnicianRecord
	Token  string
}

type authCtxKey struct{}

// Router coordinates Telegram command and callback handlers, DM enforcement, and auth middleware.
type Router struct {
	store           *store.TechnicianStore
	sdp             *sdp.Service
	requestsPerPage int
	logger          *slog.Logger
	dialogs         *DialogManager
	listCache       *TicketListCache
	actionProviders map[string]DetailActionProvider
	actionOrder     []DetailActionProvider
	listProviders   map[string]ListActionProvider
	listActionOrder []ListActionProvider
	templateFields  map[string][]format.TemplateField
	ui              *config.UIConfig
	uiExplicit      bool
}

// NewRouter creates a new Router with optional DetailActionProviders.
func NewRouter(
	st *store.TechnicianStore,
	sdpSvc *sdp.Service,
	requestsPerPage int,
	logger *slog.Logger,
	providers ...DetailActionProvider,
) *Router {
	if requestsPerPage < 1 {
		requestsPerPage = 8
	}
	if logger == nil {
		logger = slog.Default()
	}

	r := &Router{
		store:           st,
		sdp:             sdpSvc,
		requestsPerPage: requestsPerPage,
		logger:          logger,
		dialogs:         NewDialogManager(defaultDialogTTL),
		listCache:       NewTicketListCache(),
		actionProviders: make(map[string]DetailActionProvider, len(providers)),
		listProviders:   make(map[string]ListActionProvider),
		ui:              config.DefaultUIConfig(),
	}
	r.RegisterDetailProviders(providers...)
	return r
}

// RegisterDetailProviders registers one or more Ticket Detail action providers.
func (r *Router) RegisterDetailProviders(providers ...DetailActionProvider) {
	for _, p := range providers {
		if p == nil || p.ID() == "" {
			continue
		}
		if _, exists := r.actionProviders[p.ID()]; !exists {
			r.actionOrder = append(r.actionOrder, p)
		}
		r.actionProviders[p.ID()] = p
		if r.uiExplicit {
			if uc, ok := p.(UIConfigurable); ok {
				uc.SetUIConfig(r.ui)
			}
		}
	}
}

// RegisterListActionProviders registers one or more root Ticket List action providers (e.g., Create Ticket).
func (r *Router) RegisterListActionProviders(providers ...ListActionProvider) {
	for _, p := range providers {
		if p == nil || p.ID() == "" {
			continue
		}
		if _, exists := r.listProviders[p.ID()]; !exists {
			r.listActionOrder = append(r.listActionOrder, p)
		}
		r.listProviders[p.ID()] = p
		if r.uiExplicit {
			if uc, ok := p.(UIConfigurable); ok {
				uc.SetUIConfig(r.ui)
			}
		}
	}
}

// RegisterModules registers one or more plug-and-play Modules (implementing DetailActionProvider,
// ListActionProvider, or both) and propagates the Router's UIConfig if explicitly set.
func (r *Router) RegisterModules(modules ...Module) {
	for _, m := range modules {
		if m == nil || m.ID() == "" {
			continue
		}
		if dp, ok := m.(DetailActionProvider); ok {
			r.RegisterDetailProviders(dp)
		}
		if lp, ok := m.(ListActionProvider); ok {
			r.RegisterListActionProviders(lp)
		}
	}
}

// RegisterModuleFactories constructs and registers plug-and-play Modules from shared ModuleDeps.
func (r *Router) RegisterModuleFactories(deps ModuleDeps, factories ...ModuleFactory) {
	for _, fn := range factories {
		if fn == nil {
			continue
		}
		if mod := fn(deps); mod != nil {
			r.RegisterModules(mod)
		}
	}
}

// SetTemplateFields configures extra fields to display on the ticket detail view per SDP template ID.
func (r *Router) SetTemplateFields(fields map[string][]format.TemplateField) {
	r.templateFields = fields
}

// SetUIConfig configures features, flows, layouts, and label overrides from config.json,
// automatically propagating ui to all registered UIConfigurable modules.
func (r *Router) SetUIConfig(ui *config.UIConfig) {
	if ui == nil {
		ui = config.DefaultUIConfig()
	}
	r.ui = ui
	r.uiExplicit = true

	seen := make(map[any]struct{})
	for _, p := range r.actionOrder {
		if uc, ok := p.(UIConfigurable); ok {
			seen[p] = struct{}{}
			uc.SetUIConfig(ui)
		}
	}
	for _, lp := range r.listActionOrder {
		if _, dup := seen[lp]; dup {
			continue
		}
		if uc, ok := lp.(UIConfigurable); ok {
			uc.SetUIConfig(ui)
		}
	}
}

// InvalidateUserListCache clears all cached ticket list buckets and provider session caches for a Telegram user.
func (r *Router) InvalidateUserListCache(userID int64) {
	if r == nil {
		return
	}
	if r.listCache != nil {
		r.listCache.ClearUser(userID)
	}
	seen := make(map[any]struct{})
	for _, p := range r.actionOrder {
		if clearer, ok := p.(UserCacheClearer); ok {
			seen[p] = struct{}{}
			clearer.ClearUserCache(userID)
		}
	}
	for _, lp := range r.listActionOrder {
		if _, dup := seen[lp]; dup {
			continue
		}
		if clearer, ok := lp.(UserCacheClearer); ok {
			clearer.ClearUserCache(userID)
		}
	}
}

func (r *Router) uiConfig() *config.UIConfig {
	if r == nil || r.ui == nil {
		return config.DefaultUIConfig()
	}
	return r.ui
}

func (r *Router) formatter() *format.Formatter {
	return format.NewFormatter(r.sdp.Statuses(), r.templateFields).WithBaseURL(r.sdp.BaseURL())
}

func (r *Router) isProviderEnabled(provider any) bool {
	if provider == nil {
		return false
	}
	if gate, ok := provider.(ModuleGate); ok {
		return gate.Enabled(r.uiConfig())
	}
	return true
}

func (r *Router) findTextInputProvider(actionID string) (TextInputProvider, bool) {
	if p, exists := r.actionProviders[actionID]; exists && r.isProviderEnabled(p) {
		if tip, ok := p.(TextInputProvider); ok {
			return tip, true
		}
	}
	if lp, exists := r.listProviders[actionID]; exists && r.isProviderEnabled(lp) {
		if tip, ok := lp.(TextInputProvider); ok {
			return tip, true
		}
	}
	return nil, false
}

// Register binds all command and callback handlers on b.
func (r *Router) Register(b *tgbot.Bot) {
	// Public DM commands
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "auth", tgbot.MatchTypeCommand, r.dmOnly(r.handleAuthCommand))
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "logout", tgbot.MatchTypeCommand, r.dmOnly(r.handleLogoutCommand))
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "help", tgbot.MatchTypeCommand, r.dmOnly(r.handleHelpCommand))

	// Protected DM commands
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "start", tgbot.MatchTypeCommand, r.dmOnly(r.requireAuth(r.handleStartCommand)))
	b.RegisterHandler(tgbot.HandlerTypeMessageText, "cancel", tgbot.MatchTypeCommand, r.dmOnly(r.requireAuth(r.handleCancelCommand)))

	// Callback queries
	b.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, CallbackNoop, tgbot.MatchTypeExact, r.dmOnly(r.handleNoopCallback))
	b.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, CallbackMediaClose, tgbot.MatchTypeExact, r.dmOnly(r.requireAuth(r.handleMediaCloseCallback)))
	b.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, PrefixList, tgbot.MatchTypePrefix, r.dmOnly(r.requireAuth(r.handleListCallback)))
	b.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, PrefixListAction, tgbot.MatchTypePrefix, r.dmOnly(r.requireAuth(r.handleListActionCallback)))
	b.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, PrefixFilterPicker, tgbot.MatchTypePrefix, r.dmOnly(r.requireAuth(r.handleFilterPickerCallback)))
	b.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, PrefixDetail, tgbot.MatchTypePrefix, r.dmOnly(r.requireAuth(r.handleDetailCallback)))
	b.RegisterHandler(tgbot.HandlerTypeCallbackQueryData, PrefixDetailAction, tgbot.MatchTypePrefix, r.dmOnly(r.requireAuth(r.handleDetailActionCallback)))
}

// DefaultHandler handles unmatched updates gracefully in private DMs and dispatches
// follow-up text messages to any active TextInputProvider dialog.
func (r *Router) DefaultHandler(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if !isPrivateUpdate(update) {
		return
	}
	if update.CallbackQuery != nil {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
		})
		return
	}
	if update.Message != nil && update.Message.From != nil && update.Message.Text != "" {
		userID := update.Message.From.ID
		dlg, ok := r.dialogs.Get(userID)
		if !ok {
			return
		}
		tip, ok := r.findTextInputProvider(dlg.ActionID)
		if !ok {
			r.dialogs.Clear(userID)
			return
		}

		rec, token, err := r.store.GetWithToken(ctx, userID)
		if err != nil {
			r.dialogs.Clear(userID)
			if errors.Is(err, store.ErrNotFound) {
				r.sendAuthPrompt(ctx, b, update.Message.Chat.ID, userID)
				return
			}
			r.logger.Error("failed to load technician token during dialog", "telegram_user_id", userID, "err", err)
			_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
				ChatID:    update.Message.Chat.ID,
				ParseMode: models.ParseModeHTML,
				Text:      "⚠️ Failed to read your stored credentials. Please re-authenticate using <code>/auth &lt;your_api_token&gt;</code>.",
			})
			return
		}

		tc := &TextContext{
			Bot:                 b,
			Message:             update.Message,
			Tech:                rec,
			Token:               token,
			Dialog:              dlg,
			Dialogs:             r.dialogs,
			InvalidateListCache: func() { r.InvalidateUserListCache(rec.TelegramUserID) },
			HandleSDPErr: func(errCtx context.Context, sdpErr error) {
				r.handleSDPError(errCtx, b, dlg.ChatID, dlg.EditMessageID, rec.TelegramUserID, sdpErr)
			},
		}
		tip.HandleText(ctx, tc)
	}
}

func (r *Router) handleCancelCommand(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.Message == nil || update.Message.From == nil {
		return
	}
	sess, ok := sessionFromContext(ctx)
	if !ok {
		return
	}

	userID := sess.Record.TelegramUserID
	dlg, existed := r.dialogs.Clear(userID)
	if !existed {
		_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
			ChatID:    update.Message.Chat.ID,
			ParseMode: models.ParseModeHTML,
			Text:      "ℹ️ No active input to cancel.",
		})
		return
	}

	// Best-effort cleanup of the /cancel command message to keep the DM clean.
	_, _ = b.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    update.Message.Chat.ID,
		MessageID: update.Message.ID,
	})

	if tip, ok := r.findTextInputProvider(dlg.ActionID); ok {
		tc := &TextContext{
			Bot:                 b,
			Message:             update.Message,
			Tech:                sess.Record,
			Token:               sess.Token,
			Dialog:              dlg,
			Dialogs:             r.dialogs,
			InvalidateListCache: func() { r.InvalidateUserListCache(userID) },
			HandleSDPErr: func(errCtx context.Context, sdpErr error) {
				r.handleSDPError(errCtx, b, dlg.ChatID, dlg.EditMessageID, userID, sdpErr)
			},
		}
		tip.HandleCancel(ctx, tc)
		return
	}

	_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
		ChatID:    update.Message.Chat.ID,
		ParseMode: models.ParseModeHTML,
		Text:      "❌ Action cancelled.",
	})
}

// dmOnly ensures the handler only runs for private 1-on-1 DMs.
func (r *Router) dmOnly(next tgbot.HandlerFunc) tgbot.HandlerFunc {
	return func(ctx context.Context, b *tgbot.Bot, update *models.Update) {
		if !isPrivateUpdate(update) {
			if update.CallbackQuery != nil {
				_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
					CallbackQueryID: update.CallbackQuery.ID,
					Text:            "This bot only operates in private DMs.",
					ShowAlert:       true,
				})
			}
			return
		}
		next(ctx, b, update)
	}
}

// requireAuth verifies that the user has a stored encrypted token in SQLite before running next.
func (r *Router) requireAuth(next tgbot.HandlerFunc) tgbot.HandlerFunc {
	return func(ctx context.Context, b *tgbot.Bot, update *models.Update) {
		userID, chatID, ok := extractUserAndChatID(update)
		if !ok {
			return
		}

		rec, token, err := r.store.GetWithToken(ctx, userID)
		if err != nil {
			if update.CallbackQuery != nil {
				_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
					CallbackQueryID: update.CallbackQuery.ID,
					Text:            "Authentication required. Use /auth <token>.",
					ShowAlert:       true,
				})
			}
			if errors.Is(err, store.ErrNotFound) {
				r.sendAuthPrompt(ctx, b, chatID, userID)
				return
			}
			r.logger.Error("failed to load technician token from store", "telegram_user_id", userID, "err", err)
			_, _ = b.SendMessage(ctx, &tgbot.SendMessageParams{
				ChatID:    chatID,
				ParseMode: models.ParseModeHTML,
				Text:      "⚠️ Failed to read your stored credentials. Please re-authenticate using <code>/auth &lt;your_api_token&gt;</code>.",
			})
			return
		}

		ctxWithSession := context.WithValue(ctx, authCtxKey{}, &authSession{
			Record: rec,
			Token:  token,
		})
		next(ctxWithSession, b, update)
	}
}

func sessionFromContext(ctx context.Context) (*authSession, bool) {
	sess, ok := ctx.Value(authCtxKey{}).(*authSession)
	return sess, ok && sess != nil
}

func isPrivateUpdate(update *models.Update) bool {
	if update == nil {
		return false
	}
	if update.Message != nil {
		return update.Message.Chat.Type == models.ChatTypePrivate && update.Message.From != nil
	}
	if update.CallbackQuery != nil {
		chat, ok := extractCallbackChat(update.CallbackQuery.Message)
		return ok && chat.Type == models.ChatTypePrivate
	}
	return false
}

func extractUserAndChatID(update *models.Update) (userID int64, chatID int64, ok bool) {
	if update.Message != nil && update.Message.From != nil {
		return update.Message.From.ID, update.Message.Chat.ID, true
	}
	if update.CallbackQuery != nil {
		chat, chatOK := extractCallbackChat(update.CallbackQuery.Message)
		if !chatOK {
			return 0, 0, false
		}
		return update.CallbackQuery.From.ID, chat.ID, true
	}
	return 0, 0, false
}

func extractCallbackChat(mim models.MaybeInaccessibleMessage) (models.Chat, bool) {
	if mim.Message != nil {
		return mim.Message.Chat, true
	}
	if mim.InaccessibleMessage != nil {
		return mim.InaccessibleMessage.Chat, true
	}
	return models.Chat{}, false
}

func extractCallbackChatAndMessageID(mim models.MaybeInaccessibleMessage) (chatID int64, messageID int, ok bool) {
	if mim.Message != nil {
		return mim.Message.Chat.ID, mim.Message.ID, true
	}
	if mim.InaccessibleMessage != nil {
		return mim.InaccessibleMessage.Chat.ID, mim.InaccessibleMessage.MessageID, true
	}
	return 0, 0, false
}

func (r *Router) handleNoopCallback(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.CallbackQuery != nil {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
		})
	}
}

func (r *Router) handleMediaCloseCallback(ctx context.Context, b *tgbot.Bot, update *models.Update) {
	if update.CallbackQuery == nil {
		return
	}
	chatID, messageID, ok := extractCallbackChatAndMessageID(update.CallbackQuery.Message)
	if !ok {
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
		})
		return
	}

	deleted, err := b.DeleteMessage(ctx, &tgbot.DeleteMessageParams{
		ChatID:    chatID,
		MessageID: messageID,
	})
	if err != nil || !deleted {
		// Messages older than 48h cannot be deleted by bots; strip the stale button cleanly instead.
		_, _ = b.EditMessageReplyMarkup(ctx, &tgbot.EditMessageReplyMarkupParams{
			ChatID:    chatID,
			MessageID: messageID,
		})
		_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
			CallbackQueryID: update.CallbackQuery.ID,
			Text:            "Messages older than 48h must be deleted manually.",
		})
		return
	}

	_, _ = b.AnswerCallbackQuery(ctx, &tgbot.AnswerCallbackQueryParams{
		CallbackQueryID: update.CallbackQuery.ID,
	})
}
