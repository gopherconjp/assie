package daemon_test

import (
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/gorilla/websocket"

	"github.com/gopherconjp/assie/cmd"
)

const fakeDiscordEnv = "ASSIE_TEST_DISCORD"

func runAgainstFakeDiscord(url string) {
	discordgo.EndpointAPI = url + "/"
	discordgo.EndpointUsers = url + "/users/"
	discordgo.EndpointGuilds = url + "/guilds/"
	discordgo.EndpointChannels = url + "/channels/"
	discordgo.EndpointGateway = url + "/gateway"
	os.Exit(cmd.Run())
}

type fakeDiscord struct {
	url         string
	requests    atomic.Int64
	connections atomic.Int64
	history     atomic.Value
	refuseDM    atomic.Bool
	lastUnknown atomic.Bool
	invalid     atomic.Value
	events      chan string
	posts       chan string
	talk        atomic.Value
	stalled     chan struct{}

	mu        sync.Mutex
	conns     map[int64]*websocket.Conn
	callbacks []string
	onClose   func(n int64)
}

func (f *fakeDiscord) to(n int64, ev string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	conn := f.conns[n]
	return conn != nil && conn.WriteMessage(websocket.TextMessage, []byte(ev)) == nil
}

func (f *fakeDiscord) say(id, text string) {
	f.events <- dmEvent(id, text)
}

func (f *fakeDiscord) live() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.conns))
}

func (f *fakeDiscord) broadcast(done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case ev := <-f.events:
			for sent := false; !sent; time.Sleep(time.Millisecond) {
				select {
				case <-done:
					return
				default:
				}
				for _, n := range f.live() {
					sent = f.to(n, ev) || sent
				}
			}
		}
	}
}

func (f *fakeDiscord) answered() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.callbacks)
}

func newFakeDiscord(t *testing.T) *fakeDiscord {
	t.Helper()
	f := &fakeDiscord{events: make(chan string, 10), posts: make(chan string, 100), conns: map[int64]*websocket.Conn{}}
	f.history.Store(`[]`)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /users/@me/channels", func(w http.ResponseWriter, _ *http.Request) {
		if f.refuseDM.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if f.lastUnknown.Load() {
			_, _ = io.WriteString(w, `{"id":"1","last_message_id":null}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"1","last_message_id":"1"}`)
	})
	mux.HandleFunc("GET /channels/9", func(w http.ResponseWriter, _ *http.Request) {
		if f.stalled != nil {
			<-f.stalled
		}
		_, _ = io.WriteString(w, `{"id":"9","guild_id":"3","name":"general"}`)
	})
	mux.HandleFunc("GET /channels/9/messages", func(w http.ResponseWriter, _ *http.Request) {
		var messages []string
		ids, _ := f.talk.Load().([]string)
		for _, id := range ids {
			messages = append(messages, talk(id))
		}
		_, _ = io.WriteString(w, "["+strings.Join(messages, ",")+"]")
	})
	mux.HandleFunc("GET /guilds/3/channels", func(w http.ResponseWriter, _ *http.Request) {
		ids, ok := f.talk.Load().([]string)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `[{"id":"9","guild_id":"3","name":"general","type":0,"last_message_id":"`+ids[0]+`"}]`)
	})
	mux.HandleFunc("GET /channels/1/messages", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, f.history.Load().(string))
	})
	mux.HandleFunc("POST /channels/1/messages", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.posts <- string(body)
		_, _ = io.WriteString(w, `{"id":"100","channel_id":"1"}`)
	})
	mux.HandleFunc("GET /gateway", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"url":"ws://`+r.Host+`/ws"}`)
	})
	mux.HandleFunc("GET /ws/", func(w http.ResponseWriter, r *http.Request) {
		var up websocket.Upgrader
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		n := f.connections.Add(1)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":10,"d":{"heartbeat_interval":60000}}`))
		_, _, _ = conn.ReadMessage()
		if ev, ok := f.invalid.Load().(string); ok {
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":9,"d":false}`))
			_, _, _ = conn.ReadMessage()
			_ = conn.WriteMessage(websocket.TextMessage, []byte(ev))
			time.Sleep(300 * time.Millisecond)
		}
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"op":0,"s":1,"t":"READY","d":{"session_id":"s","user":{"id":"2","username":"bot"}}}`))
		f.mu.Lock()
		f.conns[n] = conn
		f.mu.Unlock()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				break
			}
		}
		f.mu.Lock()
		delete(f.conns, n)
		onClose := f.onClose
		f.mu.Unlock()
		if onClose != nil {
			onClose(n)
		}
	})
	mux.HandleFunc("POST /interactions/{id}/{token}/callback", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		again := slices.Contains(f.callbacks, r.PathValue("id"))
		f.callbacks = append(f.callbacks, r.PathValue("id"))
		if again {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"code":40060,"message":"Interaction has already been acknowledged."}`)
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	done := make(chan struct{})
	t.Cleanup(func() { close(done); srv.Close() })
	go f.broadcast(done)
	f.url = srv.URL
	return f
}

func dm(id, text string) string {
	return `{"id":"` + id + `","channel_id":"1","content":"` + text + `","author":{"id":"4"}}`
}

func dmEvent(id, text string) string {
	return `{"op":0,"s":2,"t":"MESSAGE_CREATE","d":` + dm(id, text) + `}`
}

func pressEvent(id, customID string) string {
	return `{"op":0,"s":3,"t":"INTERACTION_CREATE","d":{"id":"` + id + `","token":"t","type":3,"user":{"id":"4"},"message":{"id":"100","channel_id":"1"},"data":{"custom_id":"` + customID + `","component_type":2}}}`
}

func talk(id string) string {
	return `{"id":"` + id + `","channel_id":"9","guild_id":"3","content":"talk","author":{"id":"30"}}`
}

func talkEvent(id string) string {
	return `{"op":0,"s":5,"t":"MESSAGE_CREATE","d":` + talk(id) + `}`
}

const memberMention = `{"op":0,"s":4,"t":"MESSAGE_CREATE","d":{"id":"70","channel_id":"9","guild_id":"3","content":"<@2> research","author":{"id":"21"},"mentions":[{"id":"2"}]}}`
