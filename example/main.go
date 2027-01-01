// Demo of telegram-api: go run ./example, then open http://127.0.0.1:8179
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	telegramapi "github.com/SORNISITH/telegram-api"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	var mu sync.Mutex
	var updateID atomic.Int64
	var queue []gin.H
	var sent []gin.H

	fakeTG := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		switch strings.TrimPrefix(q.URL.Path, "/botDEMO_TOKEN/") {
		case "getMe":
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"username":"demo_shop_bot"}}`)
		case "getUpdates":
			var in struct{ Offset int64 }
			_ = json.NewDecoder(q.Body).Decode(&in)
			mu.Lock()
			var pending []gin.H
			for _, u := range queue {
				if u["update_id"].(int64) >= in.Offset {
					pending = append(pending, u)
				}
			}
			mu.Unlock()
			if len(pending) == 0 {
				time.Sleep(300 * time.Millisecond) // like Telegram, which waits for news
			}
			_ = json.NewEncoder(w).Encode(gin.H{"ok": true, "result": pending})
		case "sendMessage":
			var in gin.H
			_ = json.NewDecoder(q.Body).Decode(&in)
			mu.Lock()
			sent = append(sent, in)
			mu.Unlock()
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
		default:
			_, _ = fmt.Fprint(w, `{"ok":true,"result":{}}`)
		}
	}))
	defer fakeTG.Close()

	db, err := sql.Open("sqlite", ":memory:")
	check(err)
	db.SetMaxOpenConns(1)
	defer db.Close()

	bot := telegramapi.New(telegramapi.Config{
		Token:   "DEMO_TOKEN",
		API:     fakeTG.URL,
		DB:      db,
		Dialect: "sqlite",
	})
	check(bot.Init())
	defer bot.Close()

	bot.On(func(ctx context.Context, m telegramapi.Message) (bool, error) {
		return true, bot.Send(ctx, m.Chat, "Bot echo: "+m.Text)
	})

	r := gin.New()
	check(themeui.New(themeui.Config{Router: r, Pick: func(c *gin.Context) themeui.Theme {
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		return theme
	}}).Init())
	r.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		botName, _ := bot.Name(c.Request.Context())
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{"Themes": themeui.Themes, "Theme": theme, "BotName": botName}); err != nil {
			log.Print(err)
		}
	})
	r.POST("/api/simulate", func(c *gin.Context) {
		var in struct {
			Chat int64  `json:"chat"`
			Text string `json:"text"`
		}
		if err := c.ShouldBindJSON(&in); err != nil || in.Text == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "text is required"})
			return
		}
		if in.Chat == 0 {
			in.Chat = 1001
		}
		id := updateID.Add(1)
		mu.Lock()
		queue = append(queue, gin.H{
			"update_id": id,
			"message": gin.H{
				"text": in.Text,
				"from": gin.H{"id": in.Chat},
				"chat": gin.H{"id": in.Chat, "type": "private"},
			},
		})
		mu.Unlock()
		c.JSON(http.StatusOK, gin.H{"queued": id})
	})
	r.GET("/api/messages", func(c *gin.Context) {
		mu.Lock()
		defer mu.Unlock()
		c.JSON(http.StatusOK, gin.H{"incoming": queue, "sent": sent})
	})
	check(r.Run("127.0.0.1:8179"))
}
