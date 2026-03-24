package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/nwilkens/triton-talos-bridge/pkg/mdata"
)

func main() {
	serialPath := flag.String("serial", mdata.DefaultSerialPath, "path to mdata serial device")
	talosconfigPath := flag.String("talosconfig", "/var/talosconfig", "path to talosconfig file")
	endpoint := flag.String("endpoint", "127.0.0.1", "Talos apid endpoint")
	pollInterval := flag.Duration("poll", defaultPollInterval, "command poll interval")
	statusInterval := flag.Duration("status", defaultStatusInterval, "status report interval")
	debug := flag.Bool("debug", false, "enable debug logging")
	flag.Parse()

	logLevel := slog.LevelInfo
	if *debug {
		logLevel = slog.LevelDebug
	}

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{
		Level: logLevel,
	}))
	slog.SetDefault(logger)

	slog.Info("starting mdata-bridge",
		"serial", *serialPath,
		"talosconfig", *talosconfigPath,
		"endpoint", *endpoint,
		"poll_interval", pollInterval.String(),
		"status_interval", statusInterval.String(),
	)

	mdataClient, err := mdata.NewSerialClient(*serialPath)
	if err != nil {
		slog.Error("failed to open mdata serial", "error", err)
		os.Exit(1)
	}
	defer mdataClient.Close()

	bridge := &Bridge{
		mdata:           mdataClient,
		talosconfigPath: *talosconfigPath,
		endpoint:        *endpoint,
		pollInterval:    *pollInterval,
		statusInterval:  *statusInterval,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		sig := <-sigCh
		slog.Info("received signal, shutting down", "signal", sig)
		cancel()
	}()

	if err := bridge.Run(ctx); err != nil {
		slog.Error("bridge exited with error", "error", err)
		os.Exit(1)
	}
}
