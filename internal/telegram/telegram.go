// Package telegram conecta o agente ao Telegram: comandos rápidos, botões
// inline e conversa livre com o LLM.
package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"agente-tarefas/internal/agent"
	"agente-tarefas/internal/config"
	"agente-tarefas/internal/domain"
	"agente-tarefas/internal/store"
)

// Service é o bot do Telegram e também o notificador usado pelo scheduler.
type Service struct {
	api     *bot.Bot
	ag      *agent.Agent
	st      *store.Store
	loc     *time.Location
	log     *slog.Logger
	allowed int64
	now     func() time.Time
}

// New cria o serviço. O token é obrigatório; sem ele o bot não sobe.
func New(cfg *config.Config, ag *agent.Agent, st *store.Store, log *slog.Logger) (*Service, error) {
	if strings.TrimSpace(cfg.TelegramToken) == "" {
		return nil, errors.New("TELEGRAM_BOT_TOKEN não configurado")
	}
	if ag == nil || st == nil {
		return nil, errors.New("telegram: agente e store são obrigatórios")
	}
	if log == nil {
		log = slog.Default()
	}

	s := &Service{
		ag:      ag,
		st:      st,
		loc:     cfg.Location,
		log:     log,
		allowed: cfg.TelegramAllowedUserID,
		now:     time.Now,
	}
	if s.loc == nil {
		s.loc = time.Local
	}

	api, err := bot.New(cfg.TelegramToken,
		bot.WithErrorsHandler(func(err error) {
			s.log.Error("erro interno do bot do Telegram", "erro", err)
		}),
		bot.WithAllowedUpdates(bot.AllowedUpdates{"message", "callback_query"}),
		bot.WithWorkers(1),
		bot.WithNotAsyncHandlers(),
	)
	if err != nil {
		return nil, fmt.Errorf("criar bot do Telegram: %w", err)
	}
	s.api = api
	s.register()

	return s, nil
}

// SetClock injeta um relógio determinístico nos testes.
func (s *Service) SetClock(now func() time.Time) {
	if now != nil {
		s.now = now
	}
}

// Start inicia o long polling e só retorna quando ctx é cancelado.
func (s *Service) Start(ctx context.Context) {
	if s.allowed == 0 {
		s.log.Warn("TELEGRAM_ALLOWED_USER_ID não configurado; qualquer usuário poderá falar com o bot")
	}
	s.log.Info("bot do Telegram iniciado")
	s.api.Start(ctx)
}

// Send envia uma mensagem proativa para o usuário configurado.
func (s *Service) Send(ctx context.Context, text string) error {
	if s.allowed == 0 {
		return errors.New("TELEGRAM_ALLOWED_USER_ID não configurado")
	}
	return s.SendTo(ctx, s.allowed, text, nil)
}

// SendTo envia uma mensagem para um chat específico.
func (s *Service) SendTo(ctx context.Context, chatID int64, text string, kb *models.InlineKeyboardMarkup) error {
	for _, part := range chunkText(text, maxMessageRunes) {
		params := &bot.SendMessageParams{
			ChatID: chatID,
			Text:   part,
		}
		if kb != nil {
			params.ReplyMarkup = kb
		}
		if _, err := s.api.SendMessage(ctx, params); err != nil {
			return fmt.Errorf("enviar mensagem: %w", err)
		}
	}
	return nil
}

func (s *Service) register() {
	s.api.RegisterHandler(bot.HandlerTypeMessageText, "start", bot.MatchTypeCommandStartOnly, s.onHelp)
	s.api.RegisterHandler(bot.HandlerTypeMessageText, "ajuda", bot.MatchTypeCommandStartOnly, s.onHelp)
	s.api.RegisterHandler(bot.HandlerTypeMessageText, "hoje", bot.MatchTypeCommandStartOnly, s.onToday)
	s.api.RegisterHandler(bot.HandlerTypeMessageText, "metas", bot.MatchTypeCommandStartOnly, s.onGoals)
	s.api.RegisterHandler(bot.HandlerTypeMessageText, "nova", bot.MatchTypeCommandStartOnly, s.onNewTask)
	s.api.RegisterHandler(bot.HandlerTypeMessageText, "concluir", bot.MatchTypeCommandStartOnly, s.onComplete)

	s.api.RegisterHandler(bot.HandlerTypeMessageText, "", bot.MatchTypePrefix, s.onText)

	s.api.RegisterHandler(bot.HandlerTypeCallbackQueryData, "done:", bot.MatchTypePrefix, s.onCallback)
	s.api.RegisterHandler(bot.HandlerTypeCallbackQueryData, "snz:", bot.MatchTypePrefix, s.onCallback)
}

func (s *Service) onHelp(ctx context.Context, _ *bot.Bot, update *models.Update) {
	msg := update.Message
	if !s.authorized(ctx, msg) {
		return
	}
	s.send(ctx, msg.Chat.ID, `Olá! Eu sou o Orga, seu organizador de tarefas e metas.

Comandos:
/hoje — tarefas de hoje e atrasadas
/metas — suas metas ativas
/nova <título> — criar uma tarefa
/concluir <id> — marcar como concluída
/ajuda — esta mensagem

Ou simplesmente escreva em linguagem natural:
"marca dentista amanhã às 15h"
"o que tenho essa semana?"
"cria a meta de correr 5 km até dezembro"`, nil)
}

func (s *Service) onToday(ctx context.Context, _ *bot.Bot, update *models.Update) {
	msg := update.Message
	if !s.authorized(ctx, msg) {
		return
	}
	now := s.now().In(s.loc)
	today := now.Format(domain.DateLayout)

	tasks, err := s.st.ListTasksDueOn(ctx, today)
	if err != nil {
		s.log.Error("listar tarefas de hoje", "erro", err)
		s.send(ctx, msg.Chat.ID, "⚠️ Não consegui carregar as tarefas agora.", nil)
		return
	}
	overdue, err := s.st.ListOverdue(ctx, today)
	if err != nil {
		s.log.Error("listar tarefas atrasadas", "erro", err)
		s.send(ctx, msg.Chat.ID, "⚠️ Não consegui carregar as tarefas agora.", nil)
		return
	}

	all := append(append([]domain.Task{}, overdue...), tasks...)
	s.send(ctx, msg.Chat.ID, renderDay(now, tasks, overdue), taskKeyboard(all))
}

func (s *Service) onGoals(ctx context.Context, _ *bot.Bot, update *models.Update) {
	msg := update.Message
	if !s.authorized(ctx, msg) {
		return
	}

	goals, err := s.st.ListGoals(ctx, domain.GoalActive, 15)
	if err != nil {
		s.log.Error("listar metas", "erro", err)
		s.send(ctx, msg.Chat.ID, "⚠️ Não consegui carregar as metas agora.", nil)
		return
	}
	for i := range goals {
		ms, err := s.st.ListMilestones(ctx, goals[i].ID)
		if err != nil {
			s.log.Warn("listar marcos da meta", "meta", goals[i].ID, "erro", err)
			continue
		}
		goals[i].Milestones = ms
	}

	s.send(ctx, msg.Chat.ID, renderGoals(goals), nil)
}

func (s *Service) onNewTask(ctx context.Context, _ *bot.Bot, update *models.Update) {
	msg := update.Message
	if !s.authorized(ctx, msg) {
		return
	}

	title, err := domain.CleanTitle(commandArgs(msg.Text))
	if err != nil {
		s.send(ctx, msg.Chat.ID, "Uso: /nova <título>\nExemplo: /nova comprar pão", nil)
		return
	}

	id, err := s.st.CreateTask(ctx, domain.Task{
		Title:    title,
		Priority: domain.PriorityMedium,
		Status:   domain.StatusOpen,
	})
	if err != nil {
		s.log.Error("criar tarefa", "erro", err)
		s.send(ctx, msg.Chat.ID, "⚠️ Não consegui criar a tarefa agora.", nil)
		return
	}

	created := domain.Task{ID: id, Title: title, Priority: domain.PriorityMedium, Status: domain.StatusOpen}
	s.send(ctx, msg.Chat.ID,
		fmt.Sprintf("✅ Tarefa #%d criada: %s\n\nSem prazo por enquanto. Diga o dia e a hora quando quiser.", id, title),
		taskKeyboard([]domain.Task{created}))
}

func (s *Service) onComplete(ctx context.Context, _ *bot.Bot, update *models.Update) {
	msg := update.Message
	if !s.authorized(ctx, msg) {
		return
	}

	raw := commandArgs(msg.Text)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		s.send(ctx, msg.Chat.ID, "Uso: /concluir <id>\nVeja os IDs em /hoje.", nil)
		return
	}

	task, err := s.st.GetTask(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.send(ctx, msg.Chat.ID, fmt.Sprintf("Não encontrei a tarefa #%d.", id), nil)
			return
		}
		s.log.Error("buscar tarefa", "erro", err, "id", id)
		s.send(ctx, msg.Chat.ID, "⚠️ Não consegui concluir a tarefa agora.", nil)
		return
	}
	if task.Status == domain.StatusDone {
		s.send(ctx, msg.Chat.ID, fmt.Sprintf("A tarefa #%d já estava concluída.", id), nil)
		return
	}
	if err := s.st.CompleteTask(ctx, id); err != nil {
		s.log.Error("concluir tarefa", "erro", err, "id", id)
		s.send(ctx, msg.Chat.ID, "⚠️ Não consegui concluir a tarefa agora.", nil)
		return
	}

	s.send(ctx, msg.Chat.ID, fmt.Sprintf("✅ #%d concluída: %s", id, task.Title), nil)
}

func (s *Service) onText(ctx context.Context, _ *bot.Bot, update *models.Update) {
	msg := update.Message
	if !s.authorized(ctx, msg) {
		return
	}

	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return
	}

	s.typing(ctx, msg.Chat.ID)
	reply, err := s.ag.Handle(ctx, msg.Chat.ID, text)
	if err != nil {
		s.log.Error("agente falhou", "erro", err)
		s.send(ctx, msg.Chat.ID, "⚠️ Algo deu errado ao processar sua mensagem. Tente de novo.", nil)
		return
	}
	s.send(ctx, msg.Chat.ID, reply, nil)
}

func (s *Service) onCallback(ctx context.Context, _ *bot.Bot, update *models.Update) {
	cb := update.CallbackQuery
	if cb == nil {
		return
	}
	if s.allowed != 0 && cb.From.ID != s.allowed {
		s.log.Warn("callback de usuário não autorizado", "user", cb.From.ID)
		s.answerCallback(ctx, cb.ID, "Acesso não autorizado.", true)
		return
	}

	chatID := s.allowed
	if cb.Message.Message != nil {
		chatID = cb.Message.Message.Chat.ID
	}

	kind, id, days, err := parseCallbackData(cb.Data)
	if err != nil {
		s.answerCallback(ctx, cb.ID, err.Error(), false)
		return
	}

	switch kind {
	case "done":
		s.handleDone(ctx, cb, chatID, id)
	case "snz":
		s.handleSnooze(ctx, cb, chatID, id, days)
	}
}

func (s *Service) handleDone(ctx context.Context, cb *models.CallbackQuery, chatID, id int64) {
	task, err := s.st.GetTask(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.answerCallback(ctx, cb.ID, fmt.Sprintf("Tarefa #%d não encontrada.", id), true)
			return
		}
		s.log.Error("buscar tarefa", "erro", err, "id", id)
		s.answerCallback(ctx, cb.ID, "Erro ao buscar a tarefa.", true)
		return
	}
	if task.Status == domain.StatusDone {
		s.answerCallback(ctx, cb.ID, fmt.Sprintf("#%d já estava concluída.", id), false)
		return
	}
	if err := s.st.CompleteTask(ctx, id); err != nil {
		s.log.Error("concluir tarefa", "erro", err, "id", id)
		s.answerCallback(ctx, cb.ID, "Não consegui concluir agora.", true)
		return
	}

	s.answerCallback(ctx, cb.ID, "Concluída ✅", false)
	s.send(ctx, chatID, fmt.Sprintf("✅ #%d concluída: %s", id, task.Title), nil)
}

func (s *Service) handleSnooze(ctx context.Context, cb *models.CallbackQuery, chatID, id int64, days int) {
	task, err := s.st.GetTask(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.answerCallback(ctx, cb.ID, fmt.Sprintf("Tarefa #%d não encontrada.", id), true)
			return
		}
		s.log.Error("buscar tarefa", "erro", err, "id", id)
		s.answerCallback(ctx, cb.ID, "Erro ao buscar a tarefa.", true)
		return
	}
	if task.Status == domain.StatusDone {
		s.answerCallback(ctx, cb.ID, fmt.Sprintf("#%d já está concluída.", id), false)
		return
	}

	base := s.now().In(s.loc)
	if task.DueDate != "" {
		if d, err := domain.ParseLocalDate(task.DueDate, s.loc); err == nil && d.After(base) {
			base = d
		}
	}
	newDate := base.AddDate(0, 0, days).Format(domain.DateLayout)
	remindAt, err := domain.RemindAt(newDate, task.DueTime, s.loc)
	if err != nil {
		s.log.Warn("recalcular lembrete", "erro", err, "id", id)
		remindAt = nil
	}
	if err := s.st.RescheduleTask(ctx, id, newDate, task.DueTime, remindAt); err != nil {
		s.log.Error("adiar tarefa", "erro", err, "id", id)
		s.answerCallback(ctx, cb.ID, "Não consegui adiar agora.", true)
		return
	}

	s.answerCallback(ctx, cb.ID, "Adiada para "+domain.DateBR(newDate), false)
	s.send(ctx, chatID, fmt.Sprintf("⏰ #%d adiada para %s: %s", id, domain.DateBR(newDate), task.Title), nil)
}

func (s *Service) authorized(ctx context.Context, msg *models.Message) bool {
	if msg == nil {
		return false
	}
	if s.allowed == 0 || (msg.From != nil && msg.From.ID == s.allowed) {
		return true
	}
	s.log.Warn("mensagem de usuário não autorizado", "user", msg.From.ID)
	s.send(ctx, msg.Chat.ID, "Acesso não autorizado. Este bot é privado.", nil)
	return false
}

func (s *Service) send(ctx context.Context, chatID int64, text string, kb *models.InlineKeyboardMarkup) {
	if err := s.SendTo(ctx, chatID, text, kb); err != nil {
		s.log.Error("falha ao enviar mensagem", "chat", chatID, "erro", err)
	}
}

func (s *Service) typing(ctx context.Context, chatID int64) {
	_, err := s.api.SendChatAction(ctx, &bot.SendChatActionParams{
		ChatID: chatID,
		Action: models.ChatActionTyping,
	})
	if err != nil {
		s.log.Debug("não foi possível enviar ação de digitando", "erro", err)
	}
}

func (s *Service) answerCallback(ctx context.Context, id, text string, alert bool) {
	_, err := s.api.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{
		CallbackQueryID: id,
		Text:            text,
		ShowAlert:       alert,
	})
	if err != nil {
		s.log.Warn("não foi possível responder ao callback", "erro", err)
	}
}
