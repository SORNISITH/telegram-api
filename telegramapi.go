// Package telegramapi:
//
//	bot := telegramapi.New(telegramapi.Config{Token: os.Getenv("TELEGRAM_TOKEN"), DB: db.DB, Dialect: string(db.Dialect)})
//	err := bot.Init()
//	bot.On(func(ctx context.Context, m telegramapi.Message) (bool, error) { return true, bot.Send(ctx, m.Chat, "Hello") })
//
// Custom: notifyapi.Config{Bot: bot} phoneapi.Config{Bot: bot}: one bot for alerts and login
package telegramapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	dbtable "github.com/SORNISITH/db-table"
)

// Config [Public]: settings and dependencies.
type Config struct {
	Token   string       // required, from @BotFather
	DB      *sql.DB      // many servers: only one of them listens, another one takes over; nil -> one server
	Dialect string       // "sqlite" (default) | "postgres" | "mysql"
	Table   string       // "nz_telegram_turn" (default)
	API     string       // "https://api.telegram.org" (default)
	Logger  *slog.Logger // slog.Default() (default)
}

// Message [Public]: what a person writes to the bot.
type Message struct {
	Chat    int64  // answer here
	From    int64  // ID of the person
	Private bool   // false in a group
	Text    string // "/start CODE"
	Phone   string // "+85512345678", the own number of the person, checked by Telegram
}

// Handler [Public]: returns true when the message was for it; an error brings the message again.
type Handler func(ctx context.Context, m Message) (bool, error)

// Error [Public]: a refusal of Telegram.
type Error struct {
	Code  int
	Text  string
	After int // seconds to wait
}

// Error [Public]: returns the message.
func (e *Error) Error() string { return fmt.Sprintf("telegram %d: %s", e.Code, e.Text) }

// turn [Private]: the server that listens now.
type turn struct {
	Name  string `db:"name,key,size=40"`
	Owner string `db:"owner,size=26"`
	Until int64  `db:"until_ms"`
}

// Module [Public]: one Telegram bot.
type Module struct {
	config   Config
	turns    dbtable.Table[turn]
	me       string // this server
	ctx      context.Context
	stop     context.CancelFunc
	busy     sync.WaitGroup
	start    sync.Once
	mu       sync.Mutex
	handlers []Handler
	name     string
}

// client [Private]: Telegram keeps a question for new messages open for 50 seconds.
var client = &http.Client{Timeout: 70 * time.Second}

// turnTime [Private]: longer than one question.
const turnTime = 100 * time.Second

// New [Public]: creates the module.
func New(config Config) *Module {
	if config.Dialect == "" {
		config.Dialect = "sqlite"
	}
	if config.Table == "" {
		config.Table = "nz_telegram_turn"
	}
	if config.API == "" {
		config.API = "https://api.telegram.org"
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	m := &Module{config: config, me: rand.Text(), turns: dbtable.Table[turn]{DB: config.DB, Dialect: config.Dialect, Name: config.Table}}
	m.ctx, m.stop = context.WithCancel(context.Background())
	return m
}

// Init [Public]: checks the config and creates the table.
func (m *Module) Init() error {
	if m.config.Token == "" {
		return errors.New("telegram-api: Token is required")
	}
	if m.config.DB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(m.ctx, time.Minute)
	defer cancel()
	if err := m.turns.Sync(ctx); err != nil {
		return fmt.Errorf("telegram-api: %w", err)
	}
	return nil
}

// Close [Public]: stops listening.
func (m *Module) Close() {
	m.stop()
	m.busy.Wait()
	if m.config.DB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// Another server can take over at once.
		if _, err := m.turns.Exec(ctx, "DELETE FROM {t} WHERE owner = ?", m.me); err != nil {
			m.config.Logger.Warn("telegram-api: end the turn", "error", err)
		}
	}
}

// On [Public]: adds a handler and starts to listen; the first handler that returns true ends the message.
func (m *Module) On(h Handler) {
	m.mu.Lock()
	m.handlers = append(m.handlers, h)
	m.mu.Unlock()
	m.start.Do(func() { m.busy.Go(m.listen) })
}

// Name [Public]: returns the name of the bot, "my_shop_bot".
func (m *Module) Name(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.name != "" {
		return m.name, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var me struct {
		Name string `json:"username"`
	}
	if err := m.Call(ctx, "getMe", nil, &me); err != nil {
		return "", err
	}
	m.name = me.Name
	return m.name, nil
}

// Send [Public]: writes a text to a chat.
func (m *Module) Send(ctx context.Context, chat int64, text string) error {
	return m.Call(ctx, "sendMessage", map[string]any{"chat_id": chat, "text": text}, nil)
}

// Call [Public]: calls a method of the Bot API; bot.Call(ctx, "sendPhoto", map[string]any{"chat_id": chat, "photo": url}, nil).
func (m *Module) Call(ctx context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, m.config.API+"/bot"+m.config.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: wrong Token or API")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		// The address holds the token: never show it.
		return errors.New(strings.ReplaceAll(err.Error(), m.config.Token, "TOKEN"))
	}
	defer response.Body.Close()
	var answer struct {
		OK     bool            `json:"ok"`
		Code   int             `json:"error_code"`
		Text   string          `json:"description"`
		Result json.RawMessage `json:"result"`
		More   struct {
			After int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&answer); err != nil {
		return fmt.Errorf("telegram %d: %w", response.StatusCode, err)
	}
	if !answer.OK {
		return &Error{answer.Code, answer.Text, answer.More.After}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer.Result, out)
}

// update [Private]: one message as Telegram sends it.
type update struct {
	ID      int64 `json:"update_id"`
	Message struct {
		Text string `json:"text"`
		From struct {
			ID int64 `json:"id"`
		} `json:"from"`
		Chat struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		Contact struct {
			Phone string `json:"phone_number"`
			User  int64  `json:"user_id"`
		} `json:"contact"`
	} `json:"message"`
}

// message [Private]: a contact of another person has no Phone.
func (u update) message() Message {
	in := u.Message
	m := Message{Chat: in.Chat.ID, From: in.From.ID, Private: in.Chat.Type == "private", Text: strings.TrimSpace(in.Text)}
	if in.Contact.Phone != "" && in.Contact.User != 0 && in.Contact.User == in.From.ID {
		m.Phone = "+" + strings.TrimPrefix(in.Contact.Phone, "+")
	}
	return m
}

// listen [Private]: reads what people write to the bot.
func (m *Module) listen() {
	next := int64(0)
	for m.ctx.Err() == nil {
		mine, err := m.myTurn(m.ctx)
		if err == nil && !mine {
			next = 0
			m.sleep(10 * time.Second)
			continue
		}
		if err == nil {
			next, err = m.read(next)
		}
		if err != nil && m.ctx.Err() == nil {
			m.config.Logger.Warn("telegram-api: listen", "error", err)
			m.sleep(15 * time.Second)
		}
	}
}

// read [Private]: asks for new messages and gives them to the handlers.
func (m *Module) read(next int64) (int64, error) {
	var updates []update
	err := m.Call(m.ctx, "getUpdates", map[string]any{"offset": next, "timeout": 50, "allowed_updates": []string{"message"}}, &updates)
	for _, u := range updates {
		if u.Message.Chat.ID != 0 {
			if err := m.handle(u.message()); err != nil {
				return next, err // the same message comes again
			}
		}
		next = u.ID + 1
	}
	return next, err
}

// handle [Private]: gives a message to the first handler that wants it.
func (m *Module) handle(message Message) error {
	m.mu.Lock()
	handlers := m.handlers[:len(m.handlers):len(m.handlers)]
	m.mu.Unlock()
	for _, h := range handlers {
		if done, err := h(m.ctx, message); done || err != nil {
			return err
		}
	}
	return nil
}

// myTurn [Private]: tells if this server listens, Telegram allows one for each bot.
func (m *Module) myTurn(ctx context.Context) (bool, error) {
	if m.config.DB == nil {
		return true, nil
	}
	now := time.Now()
	next := turn{Name: "listen", Owner: m.me, Until: now.Add(turnTime).UnixMilli()}
	n, err := m.turns.Exec(ctx, "UPDATE {t} SET owner = ?, until_ms = ? WHERE name = ? AND (owner = ? OR until_ms < ?)", next.Owner, next.Until, next.Name, m.me, now.UnixMilli())
	if err != nil || n == 1 {
		return n == 1, err
	}
	rows, err := m.turns.Find(ctx, "WHERE name = ?", next.Name)
	if err != nil || len(rows) > 0 {
		return false, err
	}
	// Fails when another server was faster.
	return m.turns.Insert(ctx, next) == nil, nil
}

// sleep [Private]: waits, or ends when the module closes.
func (m *Module) sleep(d time.Duration) {
	select {
	case <-m.ctx.Done():
	case <-time.After(d):
	}
}
