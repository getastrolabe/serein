package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/getastrolabe/serein/internal/config"
	"github.com/getastrolabe/serein/internal/pwi4"
	"github.com/getastrolabe/serein/internal/regulator"
	"github.com/getastrolabe/serein/internal/sim"
)

// TestMain lets the test binary stand for serein itself, both processes, but
// for the window.
func TestMain(m *testing.M) {
	switch {
	case os.Getenv(childEnv) != "":
		main()
		return
	case os.Getenv("SEREIN_WATCH") != "":
		watch(context.Background(), os.Getenv("SEREIN_WATCH"))
		return
	}
	os.Exit(m.Run())
}

func free(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// TestQuits asks serein to quit, with PWI4 open then closed: both processes
// end, and the heaters are off when PWI4 can still be told.
func TestQuits(t *testing.T) {
	for _, tc := range []struct {
		name string
		open bool
	}{{"PWI4 open", true}, {"PWI4 closed", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := sim.New(sim.Default(), 10)
			orders := make(chan string, 1000)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/heaters/") {
					orders <- r.URL.RawQuery
				}
				s.ServeHTTP(w, r)
			}))
			defer srv.Close()
			dir := t.TempDir()
			cfg := config.Default()
			cfg.PWI4, cfg.Listen, cfg.Regulation.Active = srv.URL, free(t), true
			path := filepath.Join(dir, "config.json")
			if err := config.Save(path, cfg); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-dir", dir)
			cmd.Env = append(os.Environ(), "SEREIN_WATCH="+path)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			ended := make(chan error, 1)
			go func() { ended <- cmd.Wait() }()
			defer func() { _ = cmd.Process.Kill() }()
			for i := 0; !running(cfg.Listen); i++ {
				if i == 100 {
					t.Fatal("the page never opened")
				}
				time.Sleep(50 * time.Millisecond)
			}
			time.Sleep(300 * time.Millisecond) // the first pass is over
			if !tc.open {
				srv.Close()
			}
			for len(orders) > 0 {
				<-orders
			}
			req, _ := http.NewRequest(http.MethodPost, "http://"+cfg.Listen+"/api/quit", nil)
			req.Header.Set("X-Serein", "1")
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			select {
			case err := <-ended:
				if err != nil {
					t.Fatalf("ended with %v", err)
				}
			case <-time.After(4 * time.Second):
				t.Fatal("still there after 4 s")
			}
			log, _ := os.ReadFile(filepath.Join(dir, "serein.log"))
			if n := strings.Count(string(log), "started, PWI4"); n != 1 {
				t.Errorf("started %d times", n)
			}
			if running(cfg.Listen) {
				t.Error("the page still answers")
			}
			if tc.open {
				got := map[string]bool{}
				for len(orders) > 0 {
					got[<-orders] = true
				}
				if !got["power=0&role=m1"] || !got["power=0&role=m2"] {
					t.Errorf("heaters not cut: %v", got)
				}
			}
		})
	}
}

// TestWindowHandler gives the page at once, passes the orders on as the
// regulation accepts them, and says so when it does not answer.
func TestWindowHandler(t *testing.T) {
	quit := make(chan struct{})
	a := &app{cfg: config.Default(), quit: func() { close(quit) }}
	regulation := httptest.NewServer(a.handler())
	defer regulation.Close()
	h := windowHandler(strings.TrimPrefix(regulation.URL, "http://"))
	ask := func(method, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://wails.localhost"+path, nil)
		r.Header.Set("X-Serein", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := ask(http.MethodPost, "/api/quit"); w.Code != http.StatusNoContent {
		t.Fatalf("quit: %d %s", w.Code, w.Body)
	}
	select {
	case <-quit:
	case <-time.After(2 * time.Second):
		t.Fatal("quit did not go through")
	}
	regulation.Close()
	if w := ask(http.MethodGet, "/"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<h1>Serein</h1>") {
		t.Errorf("page: %d", w.Code)
	}
	if w := ask(http.MethodGet, "/api/state"); w.Code != http.StatusBadGateway {
		t.Errorf("state without the regulation: %d", w.Code)
	}
}

// TestRecall gives back the last day, across two files, and nothing older.
func TestRecall(t *testing.T) {
	a, now := &app{dir: t.TempDir()}, time.Date(2026, 12, 29, 1, 0, 30, 0, time.UTC)
	one := 1.0
	for _, ago := range []time.Duration{25 * time.Hour, 23 * time.Hour, 2 * time.Minute, time.Minute} {
		v := regulator.View{At: now.Add(-ago), Mirrors: map[pwi4.Mirror]regulator.MirrorView{pwi4.M1: {Temperature: &one}}}
		if ago != time.Minute { // the last one is a minute without readings
			v.Ambient = &one
		}
		if err := a.write(v); err != nil {
			t.Fatal(err)
		}
	}
	a.recall(now)
	if len(a.history) != 3 {
		t.Fatalf("%d readings, want 3", len(a.history))
	}
	first, last := a.history[0], a.history[2]
	if !first.At.Equal(now.Add(-23*time.Hour)) || first.Ambient == nil || *first.Mirrors[pwi4.M1].Temperature != 1 {
		t.Errorf("first: %+v", first)
	}
	if last.Ambient != nil {
		t.Errorf("a missing reading came back as %v", *last.Ambient)
	}
}
