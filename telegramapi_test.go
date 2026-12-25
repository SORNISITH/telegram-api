package telegramapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dbconnector "github.com/SORNISITH/db-connector"
)

func TestListen(t *testing.T) {
	var mu sync.Mutex
	var got []string
	failed, asked := false, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch strings.TrimPrefix(q.URL.Path, "/botSECRET/") {
		case "getMe":
			fmt.Fprint(w, `{"ok":true,"result":{"username":"sok_bot"}}`)
		case "getUpdates":
			var in struct{ Offset int }
			_ = json.NewDecoder(q.Body).Decode(&in)
			all := []string{
				`{"update_id":5,"message":{"text":" /start a ","from":{"id":7},"chat":{"id":7,"type":"private"}}}`,
				`{"update_id":6,"message":{"from":{"id":7},"chat":{"id":7,"type":"private"},"contact":{"phone_number":"85512345678","user_id":7}}}`,
				`{"update_id":7,"message":{"from":{"id":7},"chat":{"id":7,"type":"private"},"contact":{"phone_number":"85599999999","user_id":8}}}`,
				`{"update_id":8,"message":{"from":{"id":7},"chat":{"id":7,"type":"private"},"contact":{"phone_number":"85599999999"}}}`,
			}
			asked++
			if in.Offset > 0 {
				all = all[min(in.Offset-5, 4):]
			}
			fmt.Fprintf(w, `{"ok":true,"result":[%s]}`, strings.Join(all, ","))
		default:
			fmt.Fprint(w, `{"ok":false,"error_code":429,"description":"slow","parameters":{"retry_after":3}}`)
		}
	}))
	defer server.Close()
	m := New(Config{Token: "SECRET", API: server.URL})
	if err := m.Init(); err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if name, err := m.Name(t.Context()); name != "sok_bot" || err != nil {
		t.Fatal(name, err)
	}
	var refused *Error
	if err := m.Send(t.Context(), 1, "x"); !errors.As(err, &refused) || refused.After != 3 {
		t.Error(err)
	}
	handler := func(_ context.Context, in Message) (bool, error) {
		got = append(got, fmt.Sprint(in.Chat, in.Private, in.Text, in.Phone))
		return true, nil
	}
	m.handlers = []Handler{func(context.Context, Message) (bool, error) {
		if !failed {
			failed = true
			return false, errors.New("the database is away")
		}
		return false, nil
	}, handler}
	next, err := m.read(0)
	if err == nil || next != 0 {
		t.Fatal("a failed message is lost: ", next, err)
	}
	if next, err = m.read(next); err != nil || next != 9 {
		t.Fatal(next, err)
	}
	if want := "7 true/start a|7 true+85512345678|7 true|7 true"; strings.Join(got, "|") != want {
		t.Errorf("%q", got)
	}
	secret := New(Config{Token: "SECRET", API: "http://127.0.0.1:1"})
	if err := secret.Call(t.Context(), "getMe", nil, nil); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Error("the error shows the token: ", err)
	}
}

func TestOneServerListens(t *testing.T) {
	db, err := dbconnector.Open(t.Context(), dbconnector.Config{Dialect: dbconnector.SQLite, DSN: filepath.Join(t.TempDir(), "a.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, b := New(Config{Token: "x", DB: db.DB}), New(Config{Token: "x", DB: db.DB})
	if err := errors.Join(a.Init(), b.Init()); err != nil {
		t.Fatal(err)
	}
	turn := func(m *Module, want bool) {
		t.Helper()
		if got, err := m.myTurn(context.Background()); got != want || err != nil {
			t.Fatal(got, err)
		}
	}
	turn(a, true)
	turn(b, false)
	turn(a, true)
	if _, err := a.turns.Exec(t.Context(), "UPDATE {t} SET until_ms = ?", time.Now().Add(-time.Second).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	turn(b, true) // a has stopped without a word
	turn(a, false)
	b.Close()
	turn(a, true)
}
