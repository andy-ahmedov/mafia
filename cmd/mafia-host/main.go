package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/andy-ahmedov/mafia/internal/httpapi"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
	"github.com/andy-ahmedov/mafia/internal/input/winraw"
	"github.com/andy-ahmedov/mafia/internal/platform"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func run() error {
	mode := flag.String("input", "", "winraw или simulated; симуляция только по явному запросу")
	dataOverride := flag.String("data-dir", "", "каталог данных для разработки")
	noBrowser := flag.Bool("no-browser", false, "не открывать браузер (для тестов)")
	flag.Parse()
	if *mode == "" {
		*mode = "winraw"
	}
	if *mode != "winraw" && *mode != "simulated" {
		return fmt.Errorf("неизвестный режим ввода %q", *mode)
	}
	if *mode == "winraw" && runtime.GOOS != "windows" {
		return fmt.Errorf("Raw Input доступен только в Windows; для разработки задайте --input=simulated")
	}
	dir, err := platform.DataDir(*dataOverride)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := platform.LockInstance(dir)
	if err != nil {
		return err
	}
	defer lock.Close()
	store, err := storage.Open(filepath.Join(dir, "mafia-host.sqlite"))
	if err != nil {
		return err
	}
	defer store.Close()
	profiles, err := store.ListProfiles(context.Background())
	if err != nil {
		return err
	}
	if *mode == "simulated" {
		if _, ok := profiles["sim:gamepad"]; !ok {
			profiles["sim:gamepad"] = input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
		}
	}
	registry := input.NewRegistry(profiles, store.SaveProfile)
	var source input.Source
	var sim *simulated.Source
	if *mode == "simulated" {
		sim = simulated.New()
		source = sim
	} else {
		source, err = winraw.New()
		if err != nil {
			return err
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go registry.Run(ctx, source)
	server, err := httpapi.New(ctx, store, registry, sim, *mode, stop)
	if err != nil {
		return err
	}
	results := make(chan error, 1)
	go func() { results <- server.Serve() }()
	if !*noBrowser {
		if err := platform.OpenBrowser(server.BrowserURL()); err != nil {
			stop()
			return fmt.Errorf("браузер не открылся: %w", err)
		}
	}
	log.Printf("Mafia Host: %s (режим %s)", server.BaseURL(), *mode)
	select {
	case err = <-results:
		stop()
	case <-ctx.Done():
	}
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if closeErr := server.Close(closeCtx); closeErr != nil {
		return closeErr
	}
	if err != nil {
		return err
	}
	return nil
}
func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
