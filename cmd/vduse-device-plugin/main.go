package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jm1/vduse-device-plugin/pkg/deviceplugin"
	"github.com/sirupsen/logrus"
)

var (
	logLevel  = flag.String("log-level", "info", "Log level (debug, info, warn, error)")
	logFormat = flag.String("log-format", "text", "Log format (text, json)")
	version   = flag.Bool("version", false, "Print version and exit")
)

const (
	// Version of the VDUSE device plugin
	Version = "1.0.0"

	// Description of the plugin
	Description = "Kubernetes VDUSE Device Plugin"
)

func main() {
	flag.Parse()

	if *version {
		fmt.Printf("%s version %s\n", Description, Version)
		os.Exit(0)
	}

	logger := setupLogging()
	errHandler := deviceplugin.NewErrorHandler(logger, "main")
	stdErrors := deviceplugin.NewStandardErrors()

	logger.Infof("Starting %s version %s", Description, Version)

	// Load configuration from environment variables (immutable)
	config, err := deviceplugin.LoadConfigurationFromEnv()
	if err != nil {
		errHandler.HandleFatal(
			stdErrors.ConfigurationError("environment", err.Error()))
	}
	logger.Infof("Loaded configuration: %s", config.String())

	// Check if running as root (required for device access)
	if os.Geteuid() != 0 {
		errHandler.HandleFatal(
			stdErrors.ConfigurationError("user privileges", "VDUSE device plugin must run as root"))
	}

	// Check if device plugin directory exists
	if _, err := os.Stat(deviceplugin.DevicePluginPath); os.IsNotExist(err) {
		errHandler.HandleFatal(
			stdErrors.SystemError("device plugin directory check", err))
	}

	// Create multi-plugin manager with configuration
	multiPluginManager := deviceplugin.NewMultiPluginManagerWithConfig(config, logger)

	// Create pod watcher with device manager registry
	podWatcher, err := deviceplugin.NewPodWatcher(multiPluginManager.GetRegistry(), logger)
	if err != nil {
		// Log error but continue without pod watcher (non-fatal)
		watcherErr := stdErrors.ExternalError("kubernetes", "pod watcher creation", err)
		errHandler.HandleAndContinue(watcherErr)
		podWatcher = nil
	}

	// Setup graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)

	var wg sync.WaitGroup

	// Start multi-plugin manager
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := multiPluginManager.Start(); err != nil {
			managerErr := stdErrors.InternalError("multi-plugin manager", "startup failed")
			errHandler.HandleAndContinue(managerErr)
			cancel()
		}
	}()

	// Start pod watcher if available
	if podWatcher != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := podWatcher.Run(ctx); err != nil {
				watcherErr := stdErrors.ExternalError("kubernetes", "pod watcher operation", err)
				errHandler.HandleAndContinue(watcherErr)
			}
		}()
	}

	// Wait for shutdown signal
	<-sigChan
	logger.Info("Shutdown signal received, stopping components")
	cancel()

	// Stop components with error handling
	if err := multiPluginManager.Stop(); err != nil {
		stopErr := stdErrors.InternalError("multi-plugin manager", "shutdown failed")
		errHandler.HandleAndContinue(stopErr)
	}
	if podWatcher != nil {
		podWatcher.Stop()
	}

	// Wait for graceful shutdown with timeout
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		logger.Info("All components stopped gracefully")
	case <-time.After(10 * time.Second):
		timeoutErr := deviceplugin.NewError(deviceplugin.ErrorCategorySystem, "shutdown timeout exceeded").
			WithSeverity(deviceplugin.ErrorSeverityWarning).
			WithComponent("main").
			WithOperation("graceful_shutdown").
			WithMetadata("timeout", "10s").
			Error()
		errHandler.HandleAndContinue(timeoutErr)
	}

	logger.Info("VDUSE device plugin stopped")
}

// setupLogging configures the logger based on command line flags
func setupLogging() *logrus.Logger {
	logger := logrus.New()
	errHandler := deviceplugin.NewErrorHandler(logger, "setup")
	stdErrors := deviceplugin.NewStandardErrors()

	// Set log level
	level, err := logrus.ParseLevel(*logLevel)
	if err != nil {
		errHandler.HandleFatal(
			stdErrors.ConfigurationError("log-level", fmt.Sprintf("invalid log level: %s", *logLevel)))
	}
	logger.SetLevel(level)

	// Set log format
	switch *logFormat {
	case "json":
		logger.SetFormatter(&logrus.JSONFormatter{
			TimestampFormat: "2006-01-02T15:04:05.000Z07:00",
		})
	case "text":
		logger.SetFormatter(&logrus.TextFormatter{
			FullTimestamp:   true,
			TimestampFormat: "2006-01-02T15:04:05.000Z07:00",
		})
	default:
		errHandler.HandleFatal(
			stdErrors.ConfigurationError("log-format", fmt.Sprintf("invalid log format: %s", *logFormat)))
	}

	return logger
}
