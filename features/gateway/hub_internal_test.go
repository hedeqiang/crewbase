package gateway

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// keysFromMap is the old filter's reading of an event: decode the whole
// payload into map[string]any and take the string fields.
func keysFromMap(t testing.TB, b []byte) (EventKeys, bool) {
	t.Helper()
	ref := map[string]any{}
	if err := json.Unmarshal(b, &ref); err != nil {
		return EventKeys{}, false
	}
	str := func(k string) string { v, _ := ref[k].(string); return v }
	return EventKeys{Team: str("team"), Agent: str("agent"), ID: str("id"), Session: str("session"), Channel: str("channel"), Root: str("root")}, true
}

var keyCases = []string{
	`{}`,
	`null`,
	`[]`,
	`[{"team":"t"}]`,
	`"team"`,
	`42`,
	`true`,
	`{"team":"t1","agent":"a1","id":"i","session":"s","channel":"c","root":"r"}`,
	`{"team":"t1","team":"t2"}`,
	`{"team":"t1","team":5}`,
	`{"team":5,"team":"t2"}`,
	`{"Team":"upper","agent":"a"}`,
	`{"te\u0061m":"escaped-key"}`,
	`{"session":"s\"q\\","agent":"\u003cx\u003e"}`,
	`{"data":{"team":"nested","session":"nested"},"agent":"top"}`,
	`{"data":[1,2,{"x":"}"}],"root":"r"}`,
	`{"chunk":{"text":"a \"quoted\" } ] { [ text"},"session":"s1"}`,
	`{"seq":1,"time":"2026-01-01T00:00:00Z","type":"tool_result","data":{"output":"` + strings.Repeat(`x\\\"`, 100) + `"},"session":"s2"}`,
	` { "team" : "spaced" , "agent" : null } `,
	`{"team":true,"agent":false,"id":null,"session":-1.5e3,"channel":{},"root":[]}`,
	`{"a":"\\","team":"after-backslash"}`,
}

func TestScanKeysMatchesMapDecoding(t *testing.T) {
	for _, c := range keyCases {
		want, ok := keysFromMap(t, []byte(c))
		got, err := scanKeys([]byte(c))
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		if !ok {
			want = EventKeys{} // not an object: no keys
		}
		if got != want {
			t.Fatalf("%s:\n got %+v\nwant %+v", c, got, want)
		}
	}
	for _, bad := range []string{``, `{`, `{"team"`, `{"team":"x"`, `{"team":"x",`, `{"team" "x"}`, `{team:"x"}`, `{"a":{"b":1}`, `{"a":"unterminated}`} {
		if _, err := scanKeys([]byte(bad)); err == nil {
			t.Fatalf("%q: no error", bad)
		}
	}
}

func FuzzScanKeys(f *testing.F) {
	for _, c := range keyCases {
		f.Add([]byte(c))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if !json.Valid(b) {
			_, _ = scanKeys(b) // must not panic
			return
		}
		want, ok := keysFromMap(t, b)
		if !ok {
			want = EventKeys{}
		}
		got, err := scanKeys(b)
		if err != nil || got != want {
			t.Fatalf("%s: got %+v %v want %+v", b, got, err, want)
		}
	})
}

func TestRoutingKeysOfPayloads(t *testing.T) {
	type stream struct {
		Agent   string `json:"agent"`
		Session string `json:"session"`
		Chunk   any    `json:"chunk"`
	}
	type untagged struct{ Team string } // marshals as "Team": not a routing key
	cases := []struct {
		data any
		want EventKeys
	}{
		{nil, EventKeys{}},
		{struct{}{}, EventKeys{}},
		{map[string]any{"team": "t", "agent": 1}, EventKeys{Team: "t"}},
		{map[string]string{"root": "r", "id": "i"}, EventKeys{Root: "r", ID: "i"}},
		{stream{Agent: "a", Session: "s", Chunk: map[string]any{"session": "inner"}}, EventKeys{Agent: "a", Session: "s"}},
		{&stream{Agent: "a"}, EventKeys{Agent: "a"}},
		{(*stream)(nil), EventKeys{}},
		{untagged{Team: "x"}, EventKeys{}},
		{[]string{"team"}, EventKeys{}},
	}
	for _, c := range cases {
		b, err := json.Marshal(c.data)
		if err != nil {
			t.Fatal(err)
		}
		got, err := routingKeys(c.data, b)
		if err != nil || got != c.want {
			t.Fatalf("%#v: got %+v %v want %+v", c.data, got, err, c.want)
		}
	}
	if _, err := routingKeys(struct{ X int }{}, []byte(`{"x":`)); err == nil {
		t.Fatal("truncated payload not reported")
	}
}

type countingPayload struct {
	n    *atomic.Int32
	Team string
}

func (p countingPayload) MarshalJSON() ([]byte, error) {
	p.n.Add(1)
	return json.Marshal(map[string]string{"team": p.Team})
}

func recv(t *testing.T, s *subscriber) string {
	t.Helper()
	select {
	case b := <-s.q:
		return string(b)
	case <-time.After(time.Second):
		t.Fatal("no frame")
		return ""
	}
}

func TestPublishEncodesOnceAndFilters(t *testing.T) {
	h := NewHub()
	var n atomic.Int32
	h.Publish("x", countingPayload{n: &n})
	if n.Load() != 0 {
		t.Fatal("marshalled with no subscribers")
	}
	var calls atomic.Int32
	h.SetFilter(func(dev string, e *Event) bool {
		calls.Add(1)
		return dev == "admin" || e.Keys.Team == "pub"
	})
	admin1, admin2 := h.subscribeDevice("admin", false), h.subscribeDevice("admin", false)
	bob := h.subscribeDevice("bob", false)
	cat := h.subscribeDevice("cat", false)
	h.Publish("team.x", countingPayload{n: &n, Team: "secret"})
	h.Publish("team.x", countingPayload{n: &n, Team: "pub"})
	if n.Load() != 2 {
		t.Fatalf("marshalled %d times for 2 events", n.Load())
	}
	// one verdict per device per event (admin has two streams)
	if calls.Load() != 6 {
		t.Fatalf("filter called %d times", calls.Load())
	}
	want1 := "event: team.x\ndata: {\"team\":\"secret\"}\n\n"
	want2 := "event: team.x\ndata: {\"team\":\"pub\"}\n\n"
	for _, s := range []*subscriber{admin1, admin2} {
		if got := recv(t, s); got != want1 {
			t.Fatalf("admin got %q", got)
		}
		if got := recv(t, s); got != want2 {
			t.Fatalf("admin got %q", got)
		}
	}
	for _, s := range []*subscriber{bob, cat} {
		if got := recv(t, s); got != want2 {
			t.Fatalf("%s got %q", s.deviceID, got)
		}
	}
	// SSE framing cannot be broken by a type
	h.Publish("bad\ntype", map[string]string{})
	h.Publish("unmarshalable", func() {})
	select {
	case b := <-bob.q:
		t.Fatalf("unexpected frame %q", b)
	default:
	}
}

func TestPublishDropsSlowSubscriberWithoutBlocking(t *testing.T) {
	h := NewHub()
	slow := h.subscribeDevice("slow", false)
	fast := h.subscribeDevice("fast", false)
	got := make(chan int, 2*subQueue)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case b := <-fast.q:
				var v struct{ N int }
				_, data, _ := strings.Cut(string(b), "data: ")
				_ = json.Unmarshal([]byte(strings.TrimSpace(data)), &v)
				got <- v.N
			case <-time.After(time.Second):
				return
			}
		}
	}()
	start := time.Now()
	for i := 0; i < subQueue+10; i++ {
		h.Publish("n", map[string]int{"N": i})
		if i < subQueue-1 {
			// keep the fast reader ahead so only the slow one overflows
			for len(fast.q) > 0 {
				time.Sleep(time.Microsecond)
			}
		}
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("Publish blocked")
	}
	select {
	case <-slow.gone:
	default:
		t.Fatal("slow subscriber not dropped")
	}
	for _, s := range h.list() {
		if s == slow {
			t.Fatal("slow subscriber still listed")
		}
	}
	<-done
	// the fast one got everything, in order
	if len(got) != subQueue+10 {
		t.Fatalf("fast got %d of %d", len(got), subQueue+10)
	}
	for i := 0; i < subQueue+10; i++ {
		if v := <-got; v != i {
			t.Fatalf("out of order: got %d want %d", v, i)
		}
	}
}

func TestHubSubscribeDropConcurrentWithPublish(t *testing.T) {
	h := NewHub()
	h.SetFilter(func(string, *Event) bool { return true })
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					h.Publish("x", map[string]string{"session": "s"})
				}
			}
		}()
	}
	for i := 0; i < 200; i++ {
		s := h.subscribeDevice(fmt.Sprint("d", i%3), false)
		if i%2 == 0 {
			h.kick(s.deviceID)
		} else {
			h.drop(s)
		}
	}
	close(stop)
	wg.Wait()
	h.Close()
	if len(h.list()) != 0 {
		t.Fatal("subscribers left after Close")
	}
}

// A client that stops reading must not hold its stream goroutine forever.
func TestSSEWriteDeadlineFreesDeadClient(t *testing.T) {
	old := sseWriteTimeout
	sseWriteTimeout = 200 * time.Millisecond
	t.Cleanup(func() { sseWriteTimeout = old })
	h := NewHub()
	served := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.serve(w, r, "", true)
		close(served)
	}))
	defer srv.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetReadBuffer(4 << 10)
	}
	fmt.Fprintf(conn, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	br := bufio.NewReader(conn)
	for { // read up to the hello event, then stop reading
		l, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(l, "data: {}") {
			break
		}
	}
	big := map[string]string{"text": strings.Repeat("x", 1<<20)}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-served:
			return
		case <-deadline:
			t.Fatal("stream goroutine still blocked writing to a dead client")
		case <-time.After(20 * time.Millisecond):
			h.Publish("big", big)
		}
	}
}

func TestSSEStreamsQueuedFrames(t *testing.T) {
	h := NewHub()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serve(w, r, "", true) }))
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Scan() // event: hello
	for len(h.list()) == 0 {
		time.Sleep(time.Millisecond)
	}
	for i := 0; i < 50; i++ {
		h.Publish("n", map[string]int{"n": i})
	}
	i := 0
	for i < 50 && sc.Scan() {
		if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok && d != "{}" {
			if want := fmt.Sprintf(`{"n":%d}`, i); d != want {
				t.Fatalf("got %s want %s", d, want)
			}
			i++
		}
	}
	if i != 50 {
		t.Fatalf("got %d events", i)
	}
}

// ---------------------------------------------------------------- benchmarks

type benchChunk struct {
	Agent   string         `json:"agent"`
	Session string         `json:"session"`
	Chunk   map[string]any `json:"chunk"`
}

// benchFilter stands in for teams: admins see everything in their teams,
// others only the sessions of their team (a map lookup each).
func benchFilter(visible map[string]bool) Filter {
	return func(dev string, e *Event) bool {
		if strings.HasPrefix(dev, "admin") {
			return true
		}
		if e.Malformed {
			return false
		}
		return e.Keys.Session == "" || visible[e.Keys.Session]
	}
}

func benchPublish(b *testing.B, subs int, payload any) {
	h := NewHub()
	h.SetFilter(benchFilter(map[string]bool{"s1": true}))
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < subs; i++ {
		dev := fmt.Sprint("member", i)
		if i%4 == 0 {
			dev = fmt.Sprint("admin", i)
		}
		s := h.subscribeDevice(dev, false)
		wg.Add(1)
		go func() { // the SSE writer's share of the work: write the frame
			defer wg.Done()
			for {
				select {
				case f := <-s.q:
					_, _ = io.Discard.Write(f)
				case <-stop:
					return
				}
			}
		}()
	}
	subscribers := h.list()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.Publish("agent.stream", payload)
		if i%64 == 63 { // let the writers catch up: measure end-to-end throughput, no drops
			for _, s := range subscribers {
				for len(s.q) > 0 {
					runtime.Gosched()
				}
			}
		}
	}
	b.StopTimer()
	close(stop)
	wg.Wait()
	if n := len(h.list()); n != subs {
		b.Fatalf("%d subscribers dropped", subs-n)
	}
}

// BenchmarkPublishNoSubscribers is the token path with no UI open.
func BenchmarkPublishNoSubscribers(b *testing.B) {
	h := NewHub()
	payload := benchChunk{Agent: "a1", Session: "s1", Chunk: map[string]any{"type": "text", "text": "hello "}}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		h.Publish("agent.stream", payload)
	}
}

func BenchmarkPublish(b *testing.B) {
	token := benchChunk{Agent: "a1", Session: "s1", Chunk: map[string]any{"type": "text", "text": "hello "}}
	tool := benchChunk{Agent: "a1", Session: "s2", Chunk: map[string]any{"type": "tool_result", "output": strings.Repeat("result line\n", 5000)}}
	for _, n := range []int{8, 32} {
		b.Run(fmt.Sprintf("token/subs=%d", n), func(b *testing.B) { benchPublish(b, n, token) })
		b.Run(fmt.Sprintf("tool60KB/subs=%d", n), func(b *testing.B) { benchPublish(b, n, tool) })
	}
}

func TestDesktopNotificationsRespectDeviceAndFilter(t *testing.T) {
	h := NewHub()
	local := h.subscribeDevice("", true)
	remote := h.subscribeDevice("", false)
	other := h.subscribeDevice("other", true)
	h.SetFilter(func(id string, _ *Event) bool { return id != "other" })
	h.PublishDesktop("notify", "private")
	if len(local.q) != 1 || len(remote.q) != 0 || len(other.q) != 0 {
		t.Fatal("desktop event escaped scope")
	}
	h.Publish("notify", "public")
	if len(local.q) != 2 || len(remote.q) != 1 || len(other.q) != 0 {
		t.Fatal("ordinary event routing changed")
	}
}
