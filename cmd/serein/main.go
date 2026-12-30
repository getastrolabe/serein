// Command serein regulates the mirror heaters of a PlaneWave Delta-T through
// PWI4. The first process shows the window and watches over the second: if the
// regulation dies, it cuts the heaters, which would otherwise keep their last
// power, and starts it again. Closing the window ends both.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/getastrolabe/serein/internal/config"
	"github.com/getastrolabe/serein/internal/pwi4"
	"github.com/getastrolabe/serein/internal/regulator"
	"github.com/getastrolabe/serein/internal/sim"
)

const (
	childEnv  = "SEREIN_CHILD"
	tickEvery = 10 * time.Second
)

func main() {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	dir := flag.String("dir", filepath.Join(base, "serein"), "folder of the settings and logs")
	simulate := flag.String("simulate", "", "serve a simulated PWI4 on this address instead of regulating")
	flag.Parse()

	if *simulate != "" {
		s := sim.New(sim.Default(), 10)
		go func() {
			for range time.Tick(time.Second) {
				s.Advance(time.Second, 0)
			}
		}()
		log.Fatal(http.ListenAndServe(*simulate, s))
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		log.Fatal(err)
	}
	if f, err := os.OpenFile(filepath.Join(*dir, "serein.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	}
	path := filepath.Join(*dir, "config.json")
	cfg, err := config.Load(path)
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv(childEnv) != "" {
		if err := regulate(*dir, path, cfg); err != nil {
			log.Fatal(err)
		}
		return
	}
	w := newWindow(*dir, cfg.Listen)
	if running(cfg.Listen) { // from another session: two would fight over the heaters
		log.Fatalf("%s already answers", cfg.Listen)
	}
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		watch(stop, path)
		if stop.Err() == nil {
			w.Quit()
		}
	}()
	if err := w.Run(); err != nil { // the regulation goes on without a window
		log.Printf("window: %v", err)
		<-ended
	}
	cancel()
	<-ended
}

func running(listen string) bool {
	c, err := net.DialTimeout("tcp", listen, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// watch runs the regulation until it ends by itself or stop is done.
func watch(stop context.Context, path string) {
	for {
		self, err := os.Executable()
		if err != nil {
			log.Fatal(err)
		}
		cmd := exec.Command(self, os.Args[1:]...)
		cmd.Env = append(os.Environ(), childEnv+"=1")
		cmd.Stderr = os.Stderr
		detach(cmd)
		in, err := cmd.StdinPipe() // closed when this process dies, whatever the reason
		if err != nil {
			log.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			log.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		select {
		case err = <-ended:
		case <-stop.Done():
			in.Close()
			err = <-ended
			if err == nil {
				return
			}
		}
		if err == nil {
			return
		}
		log.Printf("the regulation ended unexpectedly: %v", err)
		cut(path)
		if stop.Err() != nil {
			return
		}
		time.Sleep(5 * time.Second)
	}
}

// cut asks for 0 % on the mirrors that were being regulated.
func cut(path string) {
	cfg, err := config.Load(path)
	if err != nil || !cfg.Regulation.Active {
		return
	}
	c := pwi4.New(cfg.PWI4)
	for m, s := range cfg.Regulation.Mirrors {
		if s.Enabled {
			if err := c.SetPower(context.Background(), m, 0); err != nil {
				log.Printf("%s: 0 %% could not be sent: %v", m, err)
			} else {
				log.Printf("%s: 0 %%, the regulation is down", m)
			}
		}
	}
}

func regulate(dir, path string, cfg config.Config) error {
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	ctx, quit := context.WithCancel(context.Background())
	defer quit()
	signal.Ignore(os.Interrupt) // the first process closes the pipe instead
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		quit()
	}()

	a := &app{dir: dir, path: path, cfg: cfg, quit: quit}
	a.recall(time.Now())
	a.reg = regulator.New(pwi4.New(cfg.PWI4), cfg.Regulation, log.Printf)
	srv := &http.Server{Handler: a.handler(), ReadHeaderTimeout: 5 * time.Second}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	log.Printf("started, PWI4 at %s, regulation %v", cfg.PWI4, cfg.Regulation.Active)

	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		a.reg.Tick(ctx, time.Now())
		a.record()
		select {
		case <-t.C:
		case err := <-served:
			_ = a.reg.Stop(context.Background())
			if !errors.Is(err, http.ErrServerClosed) {
				return fmt.Errorf("page: %w", err)
			}
			return nil
		case <-ctx.Done():
			// Asked to end, it ends: a PWI4 already closed takes no order, and
			// an error here would have the first process start it again.
			_ = a.reg.Stop(context.Background())
			_ = srv.Close()
			log.Print("stopped")
			return nil
		}
	}
}
