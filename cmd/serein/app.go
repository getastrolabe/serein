package main

import (
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/getastrolabe/serein/internal/config"
	"github.com/getastrolabe/serein/internal/pwi4"
	"github.com/getastrolabe/serein/internal/regulator"
)

//go:embed index.html
var page []byte

const (
	kept     = 24 * 60 // minutes shown on the page
	keptDays = 60      // files of readings
)

type app struct {
	dir, path string
	reg       *regulator.Regulator
	quit      context.CancelFunc

	mu      sync.Mutex
	cfg     config.Config
	history []regulator.View
}

func (a *app) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", servePage)
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		reply(w, map[string]any{"view": a.reg.View(), "config": a.cfg, "history": a.history})
	})
	mux.HandleFunc("POST /api/config", func(w http.ResponseWriter, r *http.Request) {
		c := config.Default()
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := a.apply(c); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/resume", func(w http.ResponseWriter, _ *http.Request) {
		a.reg.Resume()
		a.reg.Tick(context.Background(), time.Now())
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
		time.AfterFunc(200*time.Millisecond, a.quit)
	})
	return a.guard(mux)
}

func servePage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(page)
}

// guard keeps other web pages of the same browser from giving orders: they
// cannot add this header, nor use a loopback address under another name.
func (a *app) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loopback(a.cfg.Listen) && !loopback(r.Host) {
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-Serein") == "" {
			http.Error(w, "missing header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func loopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// apply takes new settings. The addresses are read at the next start.
func (a *app) apply(c config.Config) error {
	if err := c.Check(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c.PWI4, c.Listen = a.cfg.PWI4, a.cfg.Listen
	if err := config.Save(a.path, c); err != nil {
		return err
	}
	if c.Regulation.Active != a.cfg.Regulation.Active {
		log.Printf("regulation switched to %v", c.Regulation.Active)
	}
	a.cfg = c
	err := a.reg.Apply(context.Background(), c.Regulation)
	a.reg.Tick(context.Background(), time.Now())
	return err
}

// record keeps one reading a minute, on the page and in a file per day.
func (a *app) record() {
	v := a.reg.View()
	a.mu.Lock()
	defer a.mu.Unlock()
	if n := len(a.history); n > 0 && v.At.Truncate(time.Minute).Equal(a.history[n-1].At.Truncate(time.Minute)) {
		return
	}
	a.history = append(a.history, v)
	if len(a.history) > kept {
		a.history = a.history[len(a.history)-kept:]
	}
	if err := a.write(v); err != nil {
		log.Printf("readings: %v", err)
	}
}

func (a *app) readings(day time.Time) string {
	return filepath.Join(a.dir, "readings-"+day.UTC().Format(time.DateOnly)+".csv")
}

// recall gives the page the temperatures of the last day back, from the files
// of readings: serein only runs while the telescope does.
func (a *app) recall(now time.Time) {
	from := now.Add(-kept * time.Minute)
	for _, name := range []string{a.readings(from), a.readings(now)} {
		f, err := os.Open(name)
		if err != nil {
			continue
		}
		rows := csv.NewReader(f)
		rows.FieldsPerRecord = -1
		for {
			row, err := rows.Read()
			if err != nil {
				break
			}
			at, err := time.Parse(time.RFC3339, row[0])
			if err != nil || len(row) < 5 || at.Before(from) || at.After(now) {
				continue
			}
			num := func(i int) *float64 {
				if x, err := strconv.ParseFloat(row[i], 64); err == nil {
					return &x
				}
				return nil
			}
			a.history = append(a.history, regulator.View{At: at.Local(), Ambient: num(1), Backplate: num(4),
				Mirrors: map[pwi4.Mirror]regulator.MirrorView{pwi4.M1: {Temperature: num(2)}, pwi4.M2: {Temperature: num(3)}}})
		}
		f.Close()
	}
}

func (a *app) write(v regulator.View) error {
	name := a.readings(v.At)
	_, err := os.Stat(name)
	fresh := os.IsNotExist(err)
	f, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if fresh {
		a.prune(v.At)
		_ = w.Write([]string{"time", "ambient", "m1", "m2", "backplate", "m1_power", "m2_power", "m1_wanted", "m2_wanted", "m1_state", "m2_state", "m1_fans"})
	}
	num := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'f', -1, 64)
	}
	pct := func(p *int) string {
		if p == nil {
			return ""
		}
		return strconv.Itoa(*p)
	}
	fans := ""
	if v.Fans != nil {
		fans = strconv.FormatBool(*v.Fans)
	}
	m1, m2 := v.Mirrors[pwi4.M1], v.Mirrors[pwi4.M2]
	_ = w.Write([]string{v.At.UTC().Format(time.RFC3339), num(v.Ambient), num(m1.Temperature), num(m2.Temperature), num(v.Backplate),
		pct(m1.Power), pct(m2.Power), strconv.Itoa(m1.Wanted), strconv.Itoa(m2.Wanted), string(m1.State), string(m2.State), fans})
	w.Flush()
	return w.Error()
}

func (a *app) prune(now time.Time) {
	oldest := "readings-" + now.UTC().AddDate(0, 0, -keptDays).Format(time.DateOnly) + ".csv"
	files, _ := filepath.Glob(filepath.Join(a.dir, "readings-????-??-??.csv"))
	for _, f := range files {
		if filepath.Base(f) < oldest {
			_ = os.Remove(f)
		}
	}
}
