# telegram-api: One Telegram bot for the whole app

**[Example](https://sornisith.github.io/example/telegram-api)**

Receives and sends messages of one Telegram bot. Login by phone and alerts can use the same bot. With a database many servers can run: one listens, another one takes over.

## Configuration

```go
bot := telegramapi.New(telegramapi.Config{Token: os.Getenv("TELEGRAM_BOT_TOKEN"), DB: db.DB, Dialect: string(db.Dialect)})
err := bot.Init()
defer bot.Close()

phoneapi.Config{Bot: bot}  // login by phone
notifyapi.Config{Bot: bot} // alerts
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `Token` | `string` | required, from [@BotFather](https://t.me/BotFather) |
| `DB` | `*sql.DB` | none = one server only |
| `Dialect` | `string` | `"sqlite"`, `"postgres"`, `"mysql"` |
| `Table` | `string` | `"nz_telegram_turn"` |
| `API` | `string` | `"https://api.telegram.org"` |
| `Logger` | `*slog.Logger` | `slog.Default()` |

## Custom

```go
bot.On(func(ctx context.Context, m telegramapi.Message) (bool, error) {
	if m.Text != "/hours" {
		return false, nil // another handler can answer
	}
	return true, bot.Send(ctx, m.Chat, "Open 08:00 to 17:00")
})
err = bot.Call(ctx, "sendPhoto", map[string]any{"chat_id": chat, "photo": url}, nil)
```

## API

- `telegramapi.New(config Config) *Module`, `(m *Module) Init() error`, `Close()`
- `On(handler Handler)`: the first handler that returns `true` ends the message; an error brings the message again
- `Send(ctx, chat int64, text string) error`, `Call(ctx, method string, in, out any) error`, `Name(ctx) (string, error)`
- `telegramapi.Message`: `Chat`, `From`, `Private`, `Text`, `Phone`; `Phone` is only the own number of the person
- `*telegramapi.Error`: `Code`, `Text`, `After`

## Limits

- One token = one `Module`. A second program with the same token takes messages away.
- A bot with a webhook does not work with this module: remove the webhook first.
- Telegram keeps messages for 24 hours when no server runs.
