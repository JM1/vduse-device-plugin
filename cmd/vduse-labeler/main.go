package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jm1/vduse-device-plugin/pkg/webhook"
	"github.com/sirupsen/logrus"
)

var (
	addr      = flag.String("addr", ":8443", "The address to listen on for HTTPS requests")
	certFile  = flag.String("cert-file", "", "Path to the TLS certificate file")
	keyFile   = flag.String("key-file", "", "Path to the TLS private key file")
	logLevel  = flag.String("log-level", "info", "Log level (debug, info, warn, error)")
	logFormat = flag.String("log-format", "text", "Log format (text, json)")
	version   = flag.Bool("version", false, "Print version and exit")
)

const (
	// Version of the VDUSE labeling admission controller
	Version = "1.0.0"
	// Description of the admission controller
	Description = "VDUSE Device Labeling Admission Controller"
)

func main() {
	flag.Parse()

	if *version {
		fmt.Printf("%s version %s\n", Description, Version)
		os.Exit(0)
	}

	logger := setupLogging()
	logger.Infof("Starting %s version %s", Description, Version)

	// Validate required flags
	if *certFile == "" || *keyFile == "" {
		logger.Fatal("Both --cert-file and --key-file are required for HTTPS webhook server")
	}

	// Create the VDUSE labeler
	labeler := webhook.NewVDUSELabeler(logger)

	// Handle shutdown signals
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	// Start the webhook server in a goroutine
	serverErrChan := make(chan error, 1)
	go func() {
		logger.Infof("Starting webhook server on %s", *addr)
		if err := labeler.Start(*addr, *certFile, *keyFile); err != nil {
			serverErrChan <- fmt.Errorf("webhook server failed: %v", err)
		}
	}()

	// Wait for shutdown signal or server error
	select {
	case sig := <-sigChan:
		logger.Infof("Received signal %s, initiating graceful shutdown", sig)
	case err := <-serverErrChan:
		logger.WithError(err).Error("Webhook server error")
	}

	// Graceful shutdown with timeout
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer shutdownCancel()

	logger.Info("Shutting down webhook server...")
	if err := labeler.Stop(shutdownCtx); err != nil {
		logger.WithError(err).Error("Error during shutdown")
		os.Exit(1)
	}

	logger.Info("Webhook server stopped gracefully")
}

func setupLogging() *logrus.Logger {
	logger := logrus.New()

	// Set log level
	level, err := logrus.ParseLevel(*logLevel)
	if err != nil {
		logger.Warnf("Invalid log level '%s', defaulting to info", *logLevel)
		level = logrus.InfoLevel
	}
	logger.SetLevel(level)

	// Set log format
	switch *logFormat {
	case "json":
		logger.SetFormatter(&logrus.JSONFormatter{
			TimestampFormat: time.RFC3339,
		})
	case "text":
		logger.SetFormatter(&logrus.TextFormatter{
			FullTimestamp:   true,
			TimestampFormat: time.RFC3339,
		})
	default:
		logger.Warnf("Invalid log format '%s', defaulting to text", *logFormat)
		logger.SetFormatter(&logrus.TextFormatter{
			FullTimestamp:   true,
			TimestampFormat: time.RFC3339,
		})
	}

	return logger
}
